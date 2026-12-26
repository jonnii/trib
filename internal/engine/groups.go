package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// groups runs checks on a batch and its predicted successor, and on
// pieces of failed batches. Only the lander can advance the branch.
type groups struct {
	*lander
	most int             // how many batches are tried at once, the one that is landing included
	ctx  context.Context // ends when trib does, unlike that of a landing
	done bell            // rings when one of them has an answer

	checks      runningChecks
	running     []*group
	ready       []string            // tips that passed in a group, or can't be to blame for one that failed
	from        map[string]string   // the run that failed and has each tip tried again
	split       []splitPart         // parts of groups that failed, to be tried next
	alone       []string            // tips that failed by themselves while nothing says that the checks work
	fresh       bool                // what is landing wasn't in a group before
	broken      string              // the newest commit, if checks fail that aren't known to pass there
	sound       []plannedCheck      // checks that pass on the commit that the newest groups build on
	on          string              // which is this one
	files       map[string][]string // what each tip changes
	good        float64             // how much work landed lately
	bad         float64             // and was to blame for a failure
	ahead       bool                // whether to try work on top of what isn't checked yet
	landedSizes []int               // successful ordinary batches, oldest first
	splitSize   int                 // size of the original failed batch, before dividing it
	rejected    bool                // a split proved a request was at fault
	recovering  bool                // handling an earlier failure
	recent      []bool              // which of the last batches passed
}

// A split only investigates the checks that failed. The assembled landing
// must still satisfy every check, even when all parts passed.
type splitPart struct {
	tips   []string
	checks []string
}

// group is some work whose checks run, on the branch as it was then.
type group struct {
	*attempt
	trees  []string
	tip    string   // the last merge
	ahead  *aheadOf // set until what it builds on has landed
	trib   *Trib    // its own, since the landing uses the other one at the same time
	checks []plannedCheck
	sound  []plannedCheck // those that passed without the work
	why    *failure       // of work that is alone, if this runs its checks without it
	stop   func()
	began  time.Time
	found  *finding // which of the work is to blame, if a quick check showed that
	done   chan struct{}
	err    error
}

// Trial is a group in the report.
type Trial struct {
	Requests []RequestID `json:"requests"`
	Since    time.Time   `json:"since"`
	Run      Run         `json:"run"`
	Ahead    int         `json:"ahead,omitempty"` // how much unlanded work it is tried on top of
}

// useful says whether there is anything to gain now. While the branch needs attention,
// trib goes one step at a time.
func (g *groups) useful(head string, waiting []Request) bool {
	l := g.lander
	return (g.most > 1 || g.ahead) && l.hotfix == "" && l.back == nil && l.report.Stopped == nil && !l.report.Quarantine.open() &&
		head != l.retry.commit && head != l.batch.brokenHead && head != g.broken &&
		!slices.ContainsFunc(waiting, func(q Request) bool {
			_, first := l.first[q.Branch]
			return first || q.special() // it goes by itself
		})
}

// drop gives up on all of them.
func (g *groups) drop() {
	for _, r := range g.running {
		r.stop()
	}
	for _, r := range g.running {
		<-r.done
		g.end(r, RunPostponed, "something else has to be dealt with first")
	}
	g.finishSplit()
	g.running, g.ready, g.split, g.alone, g.from, g.report.Groups = nil, nil, nil, nil, nil, nil
}

// takeAnswers finds out what became of the groups so far, and starts none but to make sure.
func (g *groups) takeAnswers(head string, waiting []Request) error {
	if err := g.settle(head, waiting); err != nil {
		return err
	}
	if err := g.collect(waiting); err != nil {
		return err
	}
	return g.settle(head, waiting) // what one builds on may just have failed
}

// choose starts what there is room for, and returns what to land now. There may be nothing
// yet, although there is work in line.
func (g *groups) choose(head string, waiting []Request) (work []Request, err error) {
	if err := g.takeAnswers(head, waiting); err != nil {
		return nil, err
	}
	waiting = slices.DeleteFunc(slices.Clone(waiting), g.report.blocked)
	gone := func(sha string) bool { return !contains(waiting, sha) }
	g.ready, g.alone = slices.DeleteFunc(g.ready, gone), slices.DeleteFunc(g.alone, gone)
	for i := range g.split {
		g.split[i].tips = slices.DeleteFunc(g.split[i].tips, gone)
	}
	g.split = slices.DeleteFunc(g.split, func(part splitPart) bool { return len(part.tips) == 0 })
	if head == g.broken {
		g.drop()
		return g.report.apart(g.batch.choose(head, waiting, g.below)), nil
	}
	only := func(tips []string) []Request {
		return slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool { return !slices.Contains(tips, q.SHA) })
	}
	g.fresh = false
	defer g.tell()
	switch {
	case len(g.batch.cleared)+len(g.batch.suspects) > 0:
		// Groups that passed don't pass together, so they land one after another.
		work = g.report.apart(g.batch.choose(head, waiting, g.below))
	case len(g.alone) > 0:
		work = only(g.alone[:1])
	default:
		work = only(g.ready)
		work = work[:min(len(work), g.batch.maximum())]
	}

	busy := slices.Concat(g.batch.cleared, g.batch.suspects, g.ready, g.alone)
	for _, r := range g.running {
		for _, q := range r.work {
			busy = append(busy, q.SHA)
		}
	}
	for _, q := range work {
		busy = append(busy, q.SHA)
	}
	for _, part := range g.split {
		busy = append(busy, part.tips...)
	}
	rest := slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool { return slices.Contains(busy, q.SHA) })
	room := g.most
	for _, r := range g.running {
		if r.ahead == nil {
			room--
		}
	}
	if len(work) > 0 {
		room--
	}
	for len(g.split) > 0 && room > 0 {
		part := g.split[0]
		g.split = g.split[1:]
		m := merging{lander: g.lander, head: head}
		for _, q := range only(part.tips) {
			if err := m.add(q); err != nil {
				return nil, err
			}
		}
		if len(m.work) > 0 {
			if err := g.beginOn(nil, m, nil, g.newRun(g.source(m.work), head), part.checks); err != nil {
				return nil, err
			}
			room--
		}
	}
	// The available groups above are for isolating a failure. In the
	// normal path start just one batch, in queue order. Only a successor
	// built on its predicted tree may run at the same time.
	if !g.parallel {
		return g.assemble(head, work, rest)
	}
	related, err := g.related(head, rest)
	if err != nil {
		return nil, err
	}
	for room > 0 && len(related) > 0 {
		var m merging
		if m, related, err = g.fill(merging{lander: g.lander, head: head}, related); err != nil {
			return nil, err
		}
		if len(m.work) == 0 {
			break
		}
		if !g.ahead && len(work)+len(g.running) == 0 && len(related) == 0 {
			// There is no more than this, so it can land right away if it passes.
			g.fresh = true
			return m.work, nil
		}
		if err := g.start(m); err != nil {
			return nil, err
		}
		room--
	}
	return work, g.goAhead(head, work, related)
}

// assemble starts ordinary work only when no split or landing has priority.
func (g *groups) assemble(head string, work, rest []Request) ([]Request, error) {
	if len(work) > 0 || len(g.split)+len(g.alone)+len(g.batch.suspects)+len(g.batch.cleared) > 0 {
		return work, nil
	}
	if len(g.running) > 0 {
		if g.ahead && !g.recovering && len(g.running) == 1 && g.primary(g.running[0]) {
			return nil, g.goAhead(head, nil, ordered(rest))
		}
		return nil, nil
	}
	g.finishSplit()
	m, left, err := g.fill(merging{lander: g.lander, head: head}, ordered(rest))
	if err != nil || len(m.work) == 0 {
		return nil, err
	}
	if !g.ahead {
		g.fresh = true
		return m.work, nil
	}
	if err := g.start(m); err != nil {
		return nil, err
	}
	return nil, g.goAhead(head, nil, left)
}

// ordered keeps the queue order, including when two nonadjacent requests
// change the same files. fill still checks dependencies, isolation and conflicts.
func ordered(work []Request) [][]Request {
	out := make([][]Request, len(work))
	for i := range work {
		out[i] = work[i : i+1]
	}
	return out
}

// primary identifies an ordinary batch, including a successor once
// the predicted parent has landed.
func (g *groups) primary(r *group) bool {
	return !g.parallel && r.ahead == nil && r.why == nil && r.run.From == ""
}

func (g *groups) showPrimary() {
	for _, r := range g.running {
		if g.primary(r) {
			ids := batchIDs(r.work)
			g.report.Checking = &Verdict{Request: ids[0], Time: r.began}
			g.report.With = ids[1:]
			run := r.run
			g.report.Run = &run
			return
		}
	}
}

// tell puts what is being tried in the report.
func (g *groups) tell() {
	g.report.Groups = nil
	for _, r := range g.running {
		if g.primary(r) {
			continue
		}
		t := Trial{Requests: batchIDs(r.work), Since: r.began, Run: r.run}
		if r.ahead != nil {
			t.Ahead = len(r.ahead.tips)
		}
		g.report.Groups = append(g.report.Groups, t)
	}
}

// size is how much work goes into a group. The more of it fails, the fewer others it
// should take along.
func (g *groups) size() int {
	if g.bad == 0 {
		return g.batch.maximum()
	}
	return min(max(1, int(0.4*(g.good+g.bad)/g.bad)), g.batch.maximum())
}

// count remembers how much work is good, and forgets it slowly.
func (g *groups) count(good, bad int) {
	if g.good+g.bad > 200 {
		g.good, g.bad = g.good/2, g.bad/2
	}
	g.good, g.bad = g.good+float64(good), g.bad+float64(bad)
}

// fill puts one group together from work that is related, oldest first, and returns what
// is left. Work that has nothing to do with each other shares a group only if all that
// is related to it fits in. What conflicts with the group waits for the next round. So does
// what builds on work that is tried somewhere else. Work that the project's hook wants
// tested by itself gets a group of its own.
func (g *groups) fill(m merging, related [][]Request) (_ merging, left [][]Request, err error) {
	size := g.size()
	if !g.parallel {
		size = g.batch.most()
	}
	for _, some := range related {
		n, alone := len(m.work), g.report.Risks[some[0].SHA].Alone
		if n >= size || n > 0 && (alone || n+len(some) > size) {
			left = append(left, some)
			continue
		}
		var later []Request
		for i, q := range some {
			if len(m.work) == size {
				later = append(later, some[i:]...)
				break
			}
			if !g.stands(q, slices.Concat(m.on, m.work)) {
				later = append(later, q)
				continue
			}
			if err := m.add(q); err != nil {
				return m, nil, err
			}
		}
		if len(later) > 0 {
			left = append(left, later)
		}
		if alone && len(m.work) > n {
			size = 0
		}
	}
	return m, left, nil
}

// related sorts work into what changes the same files, or files that the same check
// declares. It is about what is likely to fail together, so it doesn't have to be exact.
func (g *groups) related(head string, work []Request) (related [][]Request, err error) {
	if len(work) == 0 {
		return nil, nil
	}
	// Bound the scan without overflowing for an unlimited batch.
	if n := g.batch.maximum(); n <= len(work)/g.most/2 {
		work = work[:2*g.most*n]
	}
	seers := g.seers(head)
	if err := g.learnFiles(head, work); err != nil {
		return nil, err
	}
	in := map[string]int{} // the set that a file or a check belongs to
	var sets [][]int
	for i, q := range work {
		files := g.files[q.SHA]
		links := slices.Clone(files)
		for name, sees := range seers {
			if slices.ContainsFunc(files, sees) {
				links = append(links, "\x00"+name)
			}
		}
		for _, p := range append(slices.Clone(g.below[q.SHA]), q) {
			links = append(links, "\x00\x00"+p.SHA) // a stack stays together
		}
		at := len(sets)
		sets = append(sets, []int{i})
		if g.report.Risks[q.SHA].Alone {
			continue
		}
		for _, link := range links {
			if other, ok := in[link]; ok && other != at {
				sets[at] = append(sets[at], sets[other]...)
				sets[other] = nil
				for l, s := range in {
					if s == other {
						in[l] = at
					}
				}
			}
			in[link] = at
		}
	}
	for _, set := range sets {
		slices.Sort(set)
	}
	sets = slices.DeleteFunc(sets, func(set []int) bool { return len(set) == 0 })
	slices.SortFunc(sets, func(a, b []int) int { return a[0] - b[0] })
	for _, set := range sets {
		var some []Request
		for _, i := range set {
			some = append(some, work[i])
		}
		related = append(related, some)
	}
	return related, nil
}

// learnFiles finds out what each piece of work changes. What it knows of other work, it
// forgets.
func (g *groups) learnFiles(head string, work []Request) error {
	known := g.files
	g.files = map[string][]string{}
	var ask []Request
	for _, q := range work {
		if files, ok := known[q.SHA]; ok {
			g.files[q.SHA] = files
		} else {
			ask = append(ask, q)
		}
	}
	files, err := g.repo.changes(head, ask)
	maps.Copy(g.files, files)
	return err
}

// changes returns the files that each piece of work changes, with one call to git for all
// of it. Those are the ones that its commits change, even if a later one undoes that.
func (r Repo) changes(head string, work []Request) (map[string][]string, error) {
	if len(work) == 0 {
		return nil, nil
	}
	var tips []string
	for _, q := range work {
		tips = append(tips, q.SHA)
	}
	out, err := r.log(head, tips, "--name-only", "--no-renames", "--no-ext-diff", "-z", "--format=%x01%H %P")
	if err != nil {
		return nil, err
	}
	parents, changes := map[string][]string{}, map[string][]string{}
	commit := ""
	for f := range strings.SplitSeq(out, "\x00") {
		f = strings.TrimPrefix(f, "\n")
		if ids, ok := strings.CutPrefix(f, "\x01"); ok {
			f := strings.Fields(ids)
			commit, parents[f[0]] = f[0], f[1:]
		} else if f != "" {
			changes[commit] = append(changes[commit], f)
		}
	}
	found := map[string][]string{}
	for _, tip := range tips {
		seen, files := map[string]bool{}, map[string]bool{}
		for next := []string{tip}; len(next) > 0; {
			c := next[len(next)-1]
			next = next[:len(next)-1]
			if _, ok := parents[c]; !ok || seen[c] {
				continue
			}
			seen[c] = true
			for _, f := range changes[c] {
				files[f] = true
			}
			next = append(next, parents[c]...)
		}
		found[tip] = slices.Sorted(maps.Keys(files))
	}
	return found, nil
}

// seers returns which files each check gets to see, for those that don't get all of them.
func (g *groups) seers(head string) map[string]func(file string) bool {
	config, err := g.repo.config(head)
	if err != nil {
		return nil // landing says so
	}
	stage, err := config.Stage(g.stage)
	if err != nil {
		return nil
	}
	found := map[string]func(string) bool{}
	for _, name := range stage.Checks {
		c := config.Checks[name]
		if len(c.Files) == 0 || g.live.short(name, c) {
			continue
		}
		var with, without []*regexp.Regexp
		for _, p := range c.Files {
			if left, ok := strings.CutPrefix(p, "!"); ok {
				without = append(without, likely(left))
			} else {
				with = append(with, likely(p))
			}
		}
		found[name] = func(file string) bool {
			match := func(r *regexp.Regexp) bool { return r.MatchString(file) }
			return slices.ContainsFunc(with, match) && !slices.ContainsFunc(without, match)
		}
	}
	return found
}

// likely matches the files that git would for a pattern, bar rare ones.
func likely(pattern string) *regexp.Regexp {
	e := regexp.QuoteMeta(strings.TrimSuffix(pattern, "/"))
	e = strings.NewReplacer(`\*\*/`, `(?:.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`).Replace(e)
	return regexp.MustCompile(`^` + e + `(?:/.*)?$`)
}

// source returns the run that failed and has this work tried again now, if one did.
func (g *groups) source(work []Request) string {
	for _, q := range work {
		if from := g.from[q.SHA]; from != "" {
			return from
		}
	}
	return ""
}

// cameFrom remembers that for work that is tried again. It is empty for work that passed.
func (g *groups) cameFrom(run string, work []Request) {
	if g.from == nil {
		g.from = map[string]string{}
	}
	for _, q := range work {
		if g.from[q.SHA] = run; run == "" {
			delete(g.from, q.SHA)
		}
	}
}

// end writes down what came of a group.
func (g *groups) end(r *group, state, why string) {
	if g.primary(r) {
		g.worker.progress("", nil)
	}
	g.failedFor(r.attempt, r.began)
	e := r.ending()
	e.State, e.Why = state, why
	g.events.record(e)
	if state == RunPassed {
		g.cameFrom("", r.work)
	} else {
		g.cameFrom(r.run.ID, r.work)
	}
}

// start runs the checks of a group.
func (g *groups) start(m merging) error {
	return g.begin(m, nil, g.newRun(g.source(m.work), m.head))
}

// begin does that in a run. If why is set, it is one piece of work that failed for that, and
// the same checks run without it, to see whether they still work at all.
func (g *groups) begin(m merging, why *failure, run Run) error {
	return g.beginOn(nil, m, why, run, nil)
}

// beginOn is that for a group which may be ahead of its turn.
func (g *groups) beginOn(on *aheadOf, m merging, why *failure, run Run, focus []string) error {
	r := &group{tip: m.tip, ahead: on, attempt: &attempt{run: run, head: m.head, work: m.work, tree: m.tree()}, trees: m.trees, why: why, began: time.Now(), done: make(chan struct{})}
	t := g.parallelChecks(g.backend)
	r.trib = t
	commit := m.tip
	var note func(int, func(*CheckStatus))
	if why != nil {
		commit, r.checks = m.head, slices.Clone(why.checks)
		t.history.passed = nil // it has to run
		for i := range r.checks {
			in, err := g.input(r.checks[i], commit)
			if err != nil {
				return err
			}
			r.checks[i].key, r.checks[i].evidence, r.checks[i].once = in.key(r.checks[i]), "", false
		}
	} else {
		config, err := g.repo.config(r.tree)
		var stage Stage
		if err == nil {
			stage, err = g.stageOf(config, m.head, nil)
		}
		if err != nil || stage.Environment != "" {
			if on != nil {
				return nil
			}
			// Landing knows what to say about that.
			g.setAside(r)
			return nil
		}
		p, err := g.planCommit(commit, config, stage)
		if err != nil {
			return err
		}
		if len(focus) > 0 && !g.parallel {
			// If the stage changed, fall back to testing its full requirements.
			subset := slices.DeleteFunc(slices.Clone(p.checks), func(c plannedCheck) bool { return !slices.Contains(focus, c.name) })
			if len(subset) == len(focus) {
				p.checks = subset
			}
		}
		r.checks = p.checks
		if g.on != r.head && on == nil {
			g.on, g.sound = r.head, nil
		}
		for i, c := range r.checks {
			// Once other work has landed, trib doesn't look at this commit any more.
			if on == nil && !sounds(g.sound, c) && g.passes(r.head, c) {
				g.sound = append(g.sound, c)
			}
			r.checks[i].once = len(r.work) > 1
			r.checks[i].telling = len(r.work) > 1 && pinpoints(c, r.checks)
		}
		if on == nil {
			r.sound = slices.Clone(g.sound)
		}
		note = g.noteRun(r.run, r.work, p, func(checks []CheckStatus) {
			if g.parallel || run.From != "" {
				return
			}
			if on != nil {
				select {
				case <-on.turn:
				default:
					return
				}
			}
			g.worker.progress(m.work[0].id(), checks)
		})
		if on == nil {
			fmt.Fprintf(g.out, "trying %s\n", describe(r.work))
		} else {
			fmt.Fprintf(g.out, "trying %s ahead of its turn\n", describe(r.work))
		}
	}
	for i := range r.checks {
		r.checks[i].beside = g.parallel || why != nil || run.From != ""
		if on != nil {
			r.checks[i].turn = on.turn
		}
	}
	g.Trib.giveWay()
	ctx, cancel := context.WithCancel(g.ctx)
	r.stop = cancel
	runChecks := checkRun{Trib: t}
	if why == nil {
		runChecks.shared = &g.checks
		if slices.ContainsFunc(r.checks, func(c plannedCheck) bool { return c.telling }) {
			runChecks.grace = failGrace // what is to blame can be found without the slow ones
		}
	}
	// The queue can change while these checks run. Use the original
	// dependency graph and trees when narrowing a failed run.
	searcher := &lander{Trib: t, below: map[string][]Request{}}
	for _, q := range m.work {
		searcher.below[q.SHA] = slices.Clone(g.below[q.SHA])
	}
	go func() {
		defer g.done.ring()
		defer close(r.done)
		defer cancel()
		_, r.err = runChecks.execute(ctx, commit, r.checks, note)
		if f, failed := errors.AsType[*failure](r.err); failed && why == nil {
			a := attempt{work: m.work, failed: f.checks}
			if len(m.work) > 1 && pinpoints(quickest(f.checks), r.checks) {
				var err error
				a.suspects, err = searcher.suspects(m.head, &a, m.trees)
				if err != nil {
					r.err = err
					return
				}
			}
			found, err := t.search(ctx, commit, len(m.work), a.places(), f.checks, r.checks)
			if err != nil {
				r.err = err
			}
			r.found = found
		}
	}()
	g.running = append(g.running, r)
	return nil
}

// sounds says whether a check is one of those that pass.
func sounds(sound []plannedCheck, c plannedCheck) bool {
	return slices.ContainsFunc(sound, func(s plannedCheck) bool { return s.name == c.name && s.Equal(c.Check) })
}

// setAside leaves work that failed to the landing, where one piece can stop everything
// if it has to. More than one is tried by itself first.
func (g *groups) setAside(r *group) {
	if len(r.work) == 1 {
		g.alone = append(g.alone, r.work[0].SHA)
		return
	}
	for _, q := range r.work {
		g.split = append(g.split, splitPart{tips: []string{q.SHA}})
	}
}

// collect takes in what the groups found that are done.
func (g *groups) collect(waiting []Request) error {
	var errs []error
	var done []*group
	g.running = slices.DeleteFunc(g.running, func(r *group) bool {
		if r.ahead != nil {
			return false // whatever it found, it is too early to say what that means
		}
		select {
		case <-r.done:
			done = append(done, r)
			return true
		default:
		}
		// Nobody waits for it if all of it was withdrawn or landed some other way.
		if !slices.ContainsFunc(r.work, func(q Request) bool { return contains(waiting, q.SHA) }) {
			r.stop()
		}
		return false
	})
	for _, r := range done {
		if err := g.take(r); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (g *groups) take(r *group) error {
	if r.why != nil {
		r.trib.history.passed = nil // what passed there says nothing new
	}
	g.history.learn(r.trib.history)
	var f *failure
	switch {
	case errors.Is(r.err, context.Canceled):
		g.end(r, RunInterrupted, "")
		return nil
	case r.why != nil:
		if r.err == nil {
			return g.blame(r)
		} else if !errors.As(r.err, &f) {
			g.end(r, RunInterrupted, r.err.Error())
			return r.err
		}
		r.failed = r.why.checks
		g.end(r, RunPostponed, names(f.checks)[0]+" "+brokenAnyway)
		g.setAside(r) // it may not be the work at all
		return nil
	case r.err == nil:
		if g.parallel || r.run.From == "" {
			g.record(true)
		}
		for _, q := range r.work {
			g.ready = append(g.ready, q.SHA)
		}
		g.end(r, RunPassed, "")
		return nil
	case !errors.As(r.err, &f):
		g.end(r, RunInterrupted, r.err.Error())
		return r.err
	}
	if slices.ContainsFunc(f.checks, func(c plannedCheck) bool { return !sounds(r.sound, c) && !g.passes(r.head, c) }) {
		g.broken, r.failed = r.head, f.checks
		g.end(r, RunPostponed, fmt.Sprintf("%s failed, and isn't known to pass at %s", strings.Join(names(f.checks), ", "), short(r.head)))
		return nil
	}
	r.failed, r.output = f.checks, tail(f.output)
	g.recovering = true
	if g.parallel || r.run.From == "" {
		g.record(false)
	}
	if len(r.work) > 1 {
		r.attempt.why = explain(g.branch, r.head, f.checks, nil)
		// One search at a time goes on in the landing. For another one, what is to blame is
		// tried by itself while the rest lands, unless nothing shows that the check works.
		searching := len(g.batch.suspects)+len(g.batch.cleared) > 0
		if r.found != nil && (r.found.passes || !searching) {
			g.accuse(r.attempt, r.found)
		} else {
			var err error
			if r.suspects, err = g.suspects(r.head, r.attempt, r.trees); err != nil {
				return err
			}
			if len(r.suspects) == 0 {
				r.suspects = r.work
			}
		}
		g.end(r, RunSplit, r.attempt.why)
		if r.narrowed && !searching {
			// The rest lands first, so that what it clashes with is there when that is tried.
			g.batch, _ = g.batch.afterFailedLanding(r.attempt)
		} else {
			g.divide(r.run.ID, r.work, r.suspects, names(f.checks))
		}
		return nil
	}
	m := merging{lander: g.lander, head: r.head, work: r.work, trees: r.trees, tip: r.head}
	if !f.twice {
		// Nobody should have to look into a fluke, so see whether that happens again.
		if slices.ContainsFunc(f.checks, func(c plannedCheck) bool { return r.trib.history.failed[c.key].count < 2 }) {
			fmt.Fprintf(g.out, "%s failed, making sure\n", short(r.work[0].SHA))
			g.split = append(g.split, splitPart{tips: []string{r.work[0].SHA}, checks: names(f.checks)})
			g.end(r, RunPostponed, strings.Join(names(f.checks), ", ")+" failed, and is tried again to make sure")
			return nil
		}
	}
	g.failedFor(r.attempt, r.began) // the run goes on, with checks of its own
	return g.begin(m, f, r.run)
}

// divide has the work that can be to blame for a failure tried in parts, as many as there
// is room for. The rest can land.
func (g *groups) divide(run string, work, suspects []Request, checks []string) {
	if !g.parallel && g.splitSize == 0 {
		g.splitSize = len(work)
	}
	for _, q := range work {
		if !contains(suspects, q.SHA) {
			g.ready = append(g.ready, q.SHA)
		}
	}
	g.cameFrom(run, work)
	parts := min(len(suspects), max(2, g.most-len(g.running)-len(g.split)))
	fmt.Fprintf(g.out, "%d together failed, trying %d of them in %d parts for %s\n", len(work), len(suspects), parts, strings.Join(checks, ", "))
	for i := range parts {
		var part []string
		for _, q := range suspects[i*len(suspects)/parts : (i+1)*len(suspects)/parts] {
			part = append(part, q.SHA)
		}
		g.split = append(g.split, splitPart{tips: part, checks: checks})
	}
}

// blame hands back work whose checks failed twice with it, and pass without it.
func (g *groups) blame(r *group) error {
	g.count(0, 1)
	if !g.parallel && g.splitSize > 0 {
		g.rejected = true
	}
	r.failed = r.why.checks
	g.end(r, RunFailed, explain(g.branch, r.head, r.why.checks, nil))
	return g.refuse(Verdict{Request: r.work[0].id(), Time: time.Now(), Why: explain(g.branch, r.head, r.why.checks, nil),
		Log: tail(r.why.output), Checks: names(r.why.checks), Run: r.run.ID})
}

// news rings when there may be something new to land.
func (g *groups) news() <-chan struct{} {
	if g == nil {
		return nil
	}
	return g.done
}

func (g *groups) finishSplit() {
	// Cleared pieces may have landed while the culprit was still
	// being confirmed. Only a new ordinary batch can earn back the limit.
	if g.rejected {
		g.batch.shrink(g.splitSize)
	}
	g.recovering, g.splitSize, g.rejected = false, 0, false
}
