package engine

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

var (
	simReport = flag.String("sim.report", "", "write one JSON record per completed simulation to this file")
	simSeed   = flag.Uint64("sim.seed", 0, "run only the simulation with this seed, and print what happened")
	simFor    = flag.Duration("sim.for", 0, "run simulations for this long, instead of a few")
	simBudget = flag.Duration("sim.budget", 0, "like -sim.for, but also give up on what still runs by then, once one is through")
	simFrom   = flag.Uint64("sim.from", 1, "the first seed for -sim.for")
	simWith   = flag.String("sim.with", "", "with -sim.for, only run seeds that have this option, such as mutes or production")
)

// Real time stands still in a simulation, so these say from outside when to give up on it.
var simOver, simThrough atomic.Bool

// simulation draws what happens from a seed. One in three is about a main that breaks a
// lot, with quarantine on.
func simulation(seed uint64) simOptions {
	draw := func(what string, n int) int { return int(pick(seed, what) % uint64(n)) }
	o := simOptions{
		seed:        seed,
		clients:     2 + draw("clients", 5),
		works:       1 + draw("works", 3),
		quarantines: draw("quarantine", 4) > 0,
		reverts:     draw("reverts", 2) > 0,
		declared:    draw("declared", 2) > 0,
		later:       draw("later", 3) == 0,
		flaky:       []int{0, 0, 5, 15}[draw("flaky", 4)],
		net:         []int{0, 0, 2, 5}[draw("net", 4)],
		bugs:        []int{10, 25, 50}[draw("bugs", 3)],
		crashes:     draw("crashes", 4),
		pushes:      draw("pushes", 5),
		stacks:      draw("stacks", 2) > 0,
		amends:      draw("amends", 2) > 0,
		vanish:      draw("vanish", 3) == 0,
		outages:     max(0, draw("outages", 4)-1),
	}
	if draw("hard", 3) == 0 {
		o.quarantines, o.clients, o.pushes, o.crashes, o.outages = true, 3+draw("hard clients", 4), 3+draw("hard pushes", 4), 3+draw("hard crashes", 4), draw("hard outages", 3)
	}
	if seed > 3 && o.crashes > 0 && draw("event crash", 3) == 0 {
		o.crashEventKind = []EventKind{WorkLanded, CheckPassed, StagePassed, CommitsQuarantined}[draw("trigger", 4)]
	}
	o.cleanup = seed > 3 && draw("cleanup", 2) == 0
	if seed > 3 && draw("workers", 2) == 0 {
		n := 1 + draw("how many workers", 3)
		o.workers = Scale{n, n}
		o.workerFaults = draw("worker faults", 2) == 0
		if draw("scale", 2) == 0 {
			o.workers.Min = draw("minimum workers", min(n, 2))
		}
	}
	if seed > 3 && draw("groups", 2) == 0 {
		o.groups = 2 + draw("how many groups", 5)
	}
	o.quick = seed > 3 && o.declared && draw("quick", 2) == 0
	o.ahead = o.workers.Max > 0 && draw("ahead", 2) == 0
	o.risk = seed > 3 && draw("risk", 2) == 0
	if seed > 3 && draw("production", 2) == 0 {
		o.production, o.staged = true, draw("staged", 2) == 0
		o.fixes, o.backs = draw("fixes", 4), draw("backs", 3)
		o.rules = draw("rules", 2) == 0
	}
	if seed > 3 && draw("replaced", 2) == 0 {
		o.handovers = 1 + draw("handovers", 3)
	}
	if seed > 3 {
		o.pauses = max(0, draw("pauses", 4)-1)
	}
	o.odd = seed > 3 && draw("odd", 3) == 0
	o.mixed = seed > 3 && draw("mixed", 3) == 0
	o.untold = seed > 3 && draw("untold", 2) == 0
	if seed > 3 && draw("mutes", 3) == 0 {
		o.mutes, o.flaky = 1+draw("how many mutes", 4), max(o.flaky, 15)
	}
	return o
}

// has says whether one of the options is on.
func (o simOptions) has(option string) bool {
	return option == "" || !reflect.ValueOf(o).FieldByName(option).IsZero()
}

// simulate runs one, and returns what happened and what went wrong.
func simulate(t *testing.T, o simOptions) (w *world) {
	dir := t.TempDir()
	var minutes atomic.Int64 // that the clock in there has moved on
	defer notice(o.seed, &minutes)()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w = &world{simOptions: o, t: t, minutes: &minutes, ctx: ctx, dir: dir, start: time.Now(),
			seen: map[string]int{}, spoke: map[string]int{}, nth: map[string]int{}, codes: map[string]code{}, returned: map[string]Verdict{}, out: map[string]stays{}, stepped: map[string]string{}, racing: o.pushes}
		for i := range o.outages {
			from := time.Minute + time.Duration(pick(o.seed, "outage", i)%uint64(12*time.Minute))
			w.outage = append(w.outage, outage{from, from + 30*time.Second + time.Duration(pick(o.seed, "lasts", i)%uint64(12*time.Minute))})
		}
		if *simReport != "" {
			w.gitCosts = costTable{}
			seedCosts.Store(dir, w.gitCosts)
			defer seedCosts.Delete(dir)
		}
		defer w.originRefs.close()
		if o.production {
			w.staging, w.live = w.site("staging"), w.site("production")
			defer w.staging.close()
			defer w.live.close()
		}
		w.setUp(dir, "init", "--quiet", "--bare", "--template=", "--initial-branch=main", "remote.git")
		w.judge = w.join("judge")
		here := w.judge.repo.Dir
		if err := newCode().write(here); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(here, cfg.File), []byte(w.config()), 0o644); err != nil {
			t.Fatal(err)
		}
		w.setUp(here, "add", "--all")
		w.setUp(here, "commit", "--quiet", "-m", "Start")
		w.setUp(here, "push", "--quiet", "origin", "HEAD:refs/heads/main")
		if o.production {
			first := w.setUp(here, "rev-parse", "HEAD")
			w.staging.deploy(first, 0)
			w.live.deploy(first, 0)
		}
		w.join("racer")

		var wg sync.WaitGroup
		var clients []*client
		w.resize(o.workers.Min)
		wg.Go(w.watch)
		w.busy.Store(int32(o.clients) + 1)
		for i := range o.clients {
			c := w.client(fmt.Sprint("client", i))
			defer c.refs.close()
			clients = append(clients, c)
			wg.Go(c.work)
		}
		pusher := w.client("pusher")
		defer pusher.refs.close()
		clients = append(clients, pusher)
		wg.Go(pusher.pusher)
		if o.production {
			operator := w.client("operator")
			defer operator.refs.close()
			wg.Go(operator.operate)
			fixer := w.client("fixer")
			defer fixer.refs.close()
			clients = append(clients, fixer)
			w.busy.Add(1)
			wg.Go(fixer.fixer)
		}
		if o.pauses > 0 {
			w.busy.Add(1)
			wg.Go(w.client("pauser").pauser)
		}
		if o.mutes > 0 {
			w.busy.Add(1)
			wg.Go(w.client("muter").muter)
		}
		why := w.settle(clients)
		wrong := len(w.wrong)
		cancel()
		wg.Wait()
		w.workerJobs.Wait()
		if w.cut {
			w.wrong = w.wrong[:wrong] // the rest is about being stopped
			w.count("given up when time was over")
		}
		if o.workers.Max > 0 {
			time.Sleep(time.Minute) // connections take a while to close
		}
		w.count("simulated minutes")
		w.seen["simulated minutes"] = int(time.Since(w.start).Minutes())
		if why != "" {
			w.fail("it didn't settle: %s", why)
		}
		if !w.cut {
			w.verdict(clients, why == "")
		}
	})
	parties.Range(func(at, _ any) bool {
		if strings.HasPrefix(at.(string), dir+"/") {
			parties.Delete(at)
			repositories.Delete(at)
		}
		return true
	})
	return w
}

// notice ends the tests if a simulation gets stuck, until the function it returns is called.
// The clock in there stands still while something goes on without waiting for anything. How
// long all of it takes says little, since a busy machine can be many times slower.
func notice(seed uint64, minutes *atomic.Int64) (stop func()) {
	const limit = 5 * time.Minute
	done := make(chan struct{})
	go func() {
		for last := int64(-1); ; {
			select {
			case <-done:
				return
			case <-time.After(limit):
			}
			now := minutes.Load()
			if now == last {
				// Include blocked goroutines, not just this one.
				debug.SetTraceback("all")
				panic(fmt.Sprintf("seed %d is stuck after %d simulated minutes, and this shows it:\n\tgo test ./internal/engine -run TestSimulation -sim.seed %d", seed, now, seed))
			}
			last = now
		}
	}()
	return sync.OnceFunc(func() { close(done) })
}

// settle waits until all of the work is done with and nothing moves any more. It
// returns what is still open if that takes too long.
func (w *world) settle(clients []*client) (why string) {
	calm := 0
	for limit := time.Now().Add(6 * time.Hour); time.Now().Before(limit) && len(w.wrong) == 0; {
		w.sleep(time.Minute, "judge")
		w.minutes.Add(1)
		if simOver.Load() && simThrough.Load() {
			w.cut = true
			return ""
		}
		if w.busy.Load() > 0 {
			why = "clients are still working"
			continue
		}
		if why = w.open(clients); why != "" {
			calm = 0
		} else if calm++; calm >= 5 {
			w.mu.Lock()
			least := w.workers.Min
			if w.workers.Max > 0 && w.asksStep() {
				least = max(least, 1) // for the questions
			}
			extra := len(w.machines) - least
			w.mu.Unlock()
			if extra == 0 {
				return ""
			}
			why = fmt.Sprintf("%d extra workers still requested", extra)
		}
	}
	return why
}

// open says what isn't settled yet.
func (w *world) open(clients []*client) string {
	p := w.judge
	if err := p.repo.fetch(w.ctx, "main"); err != nil {
		return err.Error()
	}
	head, err := p.repo.commit("origin/main")
	if err != nil {
		return err.Error()
	}
	for _, stage := range slices.Sorted(maps.Keys(w.stages())) {
		if _, at, err := p.repo.tag("confidence/" + stage); err != nil || at != head {
			return fmt.Sprintf("confidence/%s is at %.8s and main at %.8s", stage, at, head)
		}
	}
	if w.production {
		if tip, err := p.repo.ref(p.repo.at(hotfixBranch("production"))); err != nil || tip != "" {
			return fmt.Sprintf("there are still hotfixes up to %.8s", tip)
		}
		if asked, err := p.repo.markers(hotfixBranch("production")); err != nil || len(asked) > 0 {
			return fmt.Sprintf("%d hotfixes are still in line", len(asked))
		}
	}
	rep := p.queue()
	if rep.Quarantine.open() {
		return "a quarantine is open"
	}
	requests, err := p.repo.requests("main", head)
	if err != nil {
		return err.Error()
	}
	for _, q := range requests {
		if verdict(rep.Returned, q.id()) == nil {
			return fmt.Sprintf("%s from %s is still in line", short(q.SHA), q.Branch)
		}
	}
	w.mu.Lock()
	extra := len(w.extra)
	w.mu.Unlock()
	if extra > 0 {
		return "nobody looks after some work yet"
	}
	now := p.read(head)
	for _, c := range clients {
		if !c.checking.TryLock() {
			return c.name + " is checking its work"
		}
		defer c.checking.Unlock()
		for _, work := range c.mine {
			if !work.abandoned && (work.bug != "" || work.on(now) != "all") {
				return fmt.Sprintf("main has %s of %s (%s)", work.on(now), work.id, work)
			}
		}
	}
	return ""
}

// verdict checks everything that has to be true of what trib did, by the code alone.
func (w *world) verdict(clients []*client, settled bool) {
	p := w.judge
	parties.Delete(p.repo.Dir) // git's clock doesn't matter any more
	w.setUp(p.repo.Dir, "fetch", "--quiet", "--force", "origin", "+refs/*:refs/all/*")
	// No ref leads to work that was handed back and then amended, but the remote still has it.
	alternates := filepath.Join(p.repo.Dir, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(alternates, []byte(filepath.Join(w.dir, "remote.git", "objects")+"\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
	line := strings.Fields(w.setUp(p.repo.Dir, "rev-list", "--first-parent", "--reverse", "refs/all/heads/main"))
	place := map[string]int{}
	for i, commit := range line {
		place[commit] = i + 1
	}

	// Main only ever grows, and trib never makes it worse.
	last := line[0]
	stages := w.stages()
	before := "fast" // staging
	if w.later {
		before = "slow"
	}
	passed, runs := map[string]bool{}, "" // that stage, and what staging runs
	for _, m := range w.moves {
		tag, isTag := strings.CutPrefix(m.ref, "refs/tags/confidence/")
		switch {
		case m.ref == "refs/tags/env/staging":
			runs = m.commit
		case tag == before:
			passed[m.commit] = true
		case tag == "staging":
			if !passed[m.commit] {
				w.fail("confidence/staging was moved to %.8s, which hadn't passed %s", m.commit, before)
			}
			if runs != m.commit {
				w.count("staging passes counted after it moved on")
			}
		}
		switch {
		case m.ref == "refs/heads/main":
			if place[m.commit] == 0 {
				w.fail("%.8s was on main, and is gone from its history", m.commit)
				continue
			}
			if place[m.commit] < place[last] {
				w.fail("main went back from %.8s to %.8s", last, m.commit)
			}
			was, now := p.read(last).fails("all"), p.read(m.commit).fails("all")
			if m.by == "watcher" && was == "" && now != "" {
				w.fail("trib broke main with %.8s: %s", m.commit, now)
			}
			if m.by == "watcher" && slices.ContainsFunc(w.pausedAt, func(s span) bool { return m.at.After(s.from) && m.at.Before(s.to) }) {
				w.fail("trib moved main to %.8s while landing was paused", m.commit)
			}
			last = m.commit
		case isTag:
			for _, check := range stages[tag] {
				if why := p.read(m.commit).fails(check); why != "" {
					w.fail("confidence/%s was moved to %.8s, which is broken: %s", tag, m.commit, why)
				}
			}
		}
	}

	w.checkProduction(place, clients)
	w.checkPublications()
	w.toldAll(line, settled)

	// Each piece of work landed once.
	landed := map[string]bool{}
	out := w.setUp(p.repo.Dir, "log", "--first-parent", "--format=%(trailers:key="+landedTrailer+",valueonly,separator=%x20)", "refs/all/heads/main")
	for field := range strings.FieldsSeq(out) {
		if request, ok := strings.CutPrefix(field, "request="); ok {
			if landed[request] {
				w.fail("%.8s landed twice", request)
			}
			landed[request] = true
			w.count("landed")
		}
	}

	// Main has the lines of all work that reached it, and no others.
	want, now := newCode(), p.read("refs/all/heads/main")
	outNow := p.takenOut("refs/all/heads/main")
	for _, c := range clients {
		for _, work := range c.mine {
			on := !work.abandoned
			if work.abandoned {
				// It may never have left the clone it was made in, and then git doesn't know it.
				if reached, _ := p.repo.contains("refs/all/heads/main", work.commit); reached {
					on = !slices.ContainsFunc(outNow, func(t taken) bool { return slices.ContainsFunc(p.added(t.commit), work.wrote) })
				}
			}
			if on {
				work.apply(want)
			}
		}
	}
	if settled {
		w.compare(want, now)
	}

	// Nobody was blamed for what they didn't do. A flaky check can make that happen.
	for _, t := range outNow {
		w.guilty(t)
	}
	for _, m := range w.moves {
		if m.kind == "quarantine" {
			if parent := w.setUp(p.repo.Dir, "rev-parse", m.commit+"^1"); p.read(parent).fails("all") == "" {
				w.unfair("%.8s put commits in quarantine, but nothing was wrong with %.8s", m.commit, parent)
			}
		}
	}
	for _, request := range slices.Sorted(maps.Keys(w.returned)) {
		w.rightly(w.returned[request])
	}
}

// unfair notes that somebody has to look into something for no reason. That can't always
// be avoided if checks are flaky.
func (w *world) unfair(format string, args ...any) {
	if w.flaky == 0 {
		w.fail(format, args...)
		return
	}
	w.count("unfair, with flaky checks")
	w.say("judge", fmt.Sprintf(format, args...))
}

var mergedWith = regexp.MustCompile(` failed once merged with (main|trib/hotfix/production) at ([0-9a-f]{8})(, where)?`)

// rightly makes sure that work that was handed back for failing did so on its own account.
func (w *world) rightly(v Verdict) {
	m := mergedWith.FindStringSubmatch(v.Why)
	if m == nil {
		return // a conflict, about which git is right
	}
	p := w.judge
	if m[3] != "" {
		if m[1] != "main" {
			if len(v.Checks) == 0 || !slices.ContainsFunc(v.Checks, func(check string) bool { return p.read(m[2]).fails(check) != "" }) && !w.ended(v.Time) && !w.downAt(v.Time) {
				w.unfair("%.8s was handed back because %s was broken, and it wasn't: %s", v.Request, m[2], v.Why)
			}
			w.count("handed back because of an earlier hotfix, or an outage")
			return
		}
		w.count("handed back because main was broken")
		if w.quarantines && !w.hasPassed(v.Time) {
			w.count("handed back because main never passed")
		} else if w.quarantines {
			w.unfair("%.8s was handed back because main was broken, in spite of the quarantine: %s", v.Request, v.Why)
		}
		return
	}
	tree := strings.Fields(w.setUp(p.repo.Dir, "merge-tree", "--write-tree", "--no-messages", m[2], string(v.Request)))[0]
	for _, check := range v.Checks {
		if p.read(tree).fails(check) == "" {
			if (w.workers.Max > 0 || m[1] == hotfixBranch("production")) && w.ended(v.Time) {
				// It failed in the outage, and what it was compared with passed after it, having
				// waited for a worker or for another check. Only running everything again would tell.
				w.count("handed back because an outage ended")
				continue
			}
			w.unfair("%.8s was handed back for %s, and nothing was wrong with that: %s", v.Request, check, v.Why)
		}
	}
}

func (w *world) compare(want, now code) {
	files := map[string]bool{}
	for file := range want {
		files[file] = true
	}
	for file := range now {
		files[file] = true
	}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		a, b := slices.Sorted(slices.Values(want[file])), slices.Sorted(slices.Values(now[file]))
		if slices.Equal(a, b) {
			continue
		}
		for _, line := range a {
			if !slices.Contains(b, line) {
				w.fail("%s lost %q", file, line)
			}
		}
		for i, line := range b {
			if !slices.Contains(a, line) || i > 0 && b[i-1] == line {
				w.fail("%s has %q, which shouldn't be there", file, line)
			}
		}
	}
}

// guilty makes sure that a commit that stayed out of main had something wrong with it,
// where it was or on what main had become.
func (w *world) guilty(t taken) {
	stays := w.out[t.commit]
	if t.how == "quarantine" && !strings.HasPrefix(stays.why, "broke ") {
		w.count("good commits left out")
		w.say("judge", fmt.Sprintf("%.8s stayed in quarantine: %s", t.commit, stays.why))
		return
	}
	p := w.judge
	before, after := p.read(w.setUp(p.repo.Dir, "rev-parse", t.commit+"^1")), p.read(t.commit)
	if worse(before, after) {
		return
	}
	if stays.main != "" {
		now := p.read(stays.main)
		then := now.clone()
		for file, lines := range before {
			then[file] = slices.DeleteFunc(then[file], func(line string) bool {
				return slices.Contains(lines, line) && !slices.Contains(after[file], line)
			})
		}
		for file, lines := range after {
			for _, line := range lines {
				if !slices.Contains(before[file], line) {
					then[file] = append(then[file], line)
				}
			}
		}
		if worse(now, then) {
			return
		}
	}
	w.unfair("%.8s was taken out by a %s, but nothing was wrong with it", t.commit, t.how)
}

// worse says whether some code has a problem that it didn't have before.
func worse(before, after code) bool {
	for _, check := range []string{"all", "deep"} {
		was := before.problems(check)
		if slices.ContainsFunc(after.problems(check), func(why string) bool { return !slices.Contains(was, why) }) {
			return true
		}
	}
	return false
}

func TestSimulation(t *testing.T) {
	t.Parallel()
	var report *json.Encoder
	if *simReport != "" {
		f, err := os.Create(*simReport)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := f.Close(); err != nil {
				t.Error(err)
			}
		})
		report = json.NewEncoder(f)
	}
	record := func(w *world, elapsed time.Duration) {
		if report == nil {
			return
		}
		err := report.Encode(struct {
			Seed     uint64         `json:"seed"`
			Counts   map[string]int `json:"counts"`
			Elapsed  time.Duration  `json:"elapsed_ns"`
			Git      costTable      `json:"git"`
			Failures []string       `json:"failures,omitempty"`
		}{w.seed, w.seen, elapsed, w.gitCosts, w.wrong})
		if err != nil {
			t.Error(err)
		}
	}
	if *simSeed != 0 {
		began := time.Now()
		w := simulate(t, simulation(*simSeed))
		record(w, time.Since(began))
		fmt.Printf("%+v\n%v\n", w.simOptions, w.seen)
		for _, wrong := range w.wrong {
			t.Error(wrong)
		}
		return
	}
	if *simWith != "" && !reflect.ValueOf(simOptions{}).FieldByName(*simWith).IsValid() {
		t.Fatalf("there is no option %q", *simWith)
	}
	if *simBudget > 0 {
		*simFor = *simBudget
		time.AfterFunc(*simBudget, func() { simOver.Store(true) })
	}
	// Between them these have a quarantine, a revert, conflicts, outages that stop the line, a
	// crash, a race and network trouble, and they are short.
	seeds := []uint64{2, 3}
	started := time.Now()
	total := map[string]int{}
	var mu sync.Mutex
	next := func() (seed uint64, ok bool) {
		mu.Lock()
		defer mu.Unlock()
		if *simFor > 0 {
			for *simFrom++; !simulation(*simFrom - 1).has(*simWith); *simFrom++ {
			}
			return *simFrom - 1, time.Since(started) < *simFor
		}
		if len(seeds) == 0 {
			return 0, false
		}
		seed, seeds = seeds[0], seeds[1:]
		return seed, true
	}
	for range 4 {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			for seed, ok := next(); ok; seed, ok = next() {
				began := time.Now()
				w := simulate(t, simulation(seed))
				elapsed := time.Since(began)
				t.Logf("seed %d took %s: %v", seed, elapsed.Round(time.Second/10), w.seen)
				mu.Lock()
				record(w, elapsed)
				if !w.cut {
					simThrough.Store(true)
					total["simulations"]++
				}
				for what, n := range w.seen {
					total[what] += n
				}
				mu.Unlock()
				if len(w.wrong) > 0 {
					log := filepath.Join(os.TempDir(), fmt.Sprintf("trib-sim-%d.log", seed))
					os.WriteFile(log, []byte(strings.Join(w.log, "\n")+"\n"), 0o644)
					t.Errorf("seed %d:\n\t%s\nwhat happened is in %s, and this repeats it:\n\tgo test ./internal/engine -run TestSimulation -sim.seed %d",
						seed, strings.Join(w.wrong, "\n\t"), log, seed)
				}
			}
		})
	}
	t.Cleanup(func() {
		var lines []string
		for _, what := range slices.Sorted(maps.Keys(total)) {
			lines = append(lines, fmt.Sprintf("%6d %s", total[what], what))
		}
		t.Logf("in %s:\n%s", time.Since(started).Round(time.Second/10), strings.Join(lines, "\n"))
	})
}

// toldAll makes sure that the events have every commit that reached main, once and in order,
// however often the watcher stopped halfway.
func (w *world) toldAll(line []string, settled bool) {
	repo := w.judge.repo
	tip, err := repo.ref("refs/all/trib/events/main")
	if err != nil || tip == "" {
		w.fail("there are no events: %v", err)
		return
	}
	events, err := repo.eventsSince("", tip)
	if err != nil {
		w.fail("reading the events: %v", err)
	}
	var told []string
	known, reports := newKnownWork(), state{}
	for i, e := range events {
		if err := reports.take(e); err != nil {
			w.fail("%v", err)
		}
		if e.N != int64(i+1) {
			w.fail("event %d has number %d", i+1, e.N)
		}
		w.count("event " + string(e.Kind))
		if len(e.Muted) > 0 {
			w.count("muted failures let through")
		}
		if e.State == asideState {
			w.count("set aside without an answer")
		}
		// Landing checks name the branch tip, not the tested merge. Stage
		// checks identify the exact tree, so judge those from the code alone.
		if e.Kind == CheckSkipped && e.Branch == "" {
			w.count("skipped stage checks verified")
			if why := w.judge.read(e.Commit).fails(e.Check); why != "" {
				w.fail("event %d reused %s for %s on %s: %s", e.N, e.Evidence, e.Check, e.Commit, why)
			}
		}
		was := known.Head
		if known.take(e); known.Head != was {
			told = append(told, e.Commit)
		}
	}
	w.seen["events"] = len(events)

	// The reports are what the events add up to.
	if len(reports) < 2 {
		w.fail("the events are about %d reports", len(reports))
	}
	for name, want := range reports {
		var got any
		if err := repo.readReport("refs/all/trib/"+name, &got); err != nil {
			w.fail("%v", err)
		}
		if !reflect.DeepEqual(got, want) {
			w.fail("%s says %v, and the events add up to %v", name, got, want)
		}
	}
	if len(told) == 0 {
		w.fail("the events have no commits")
		return
	}
	want := line[max(0, slices.Index(line, told[0])):]
	if len(told) > len(want) || !slices.Equal(told, want[:len(told)]) || settled && len(told) != len(want) {
		w.fail("the events have %d commits, and main has %d since the first of those\nevents %.8s\nmain   %.8s", len(told), len(want), told, want)
	}
	if settled {
		head := line[len(line)-1]
		for stage := range w.stages() {
			if got := known.Passed[stage]; got != head {
				w.fail("events say %.8s passed %s, want %.8s", got, stage, head)
			}
		}
	}
}

// Check each push separately so a later correction cannot hide a stale report.
// The remote's object store still has the intermediate report commits.
func (w *world) checkPublications() {
	var commits []string
	index := map[string]int{}
	for _, refs := range w.publications {
		for _, r := range refs {
			if r.ref != protocol.Events+"main" && !r.isReport() {
				continue
			}
			if _, ok := index[r.commit]; !ok {
				index[r.commit] = len(commits)
				commits = append(commits, r.commit)
			}
		}
	}
	blobs, err := w.judge.repo.reportBlobs(commits)
	if err != nil {
		w.fail("reading publications: %v", err)
		return
	}
	replay, published := state{}, state{}
	var last int64
	var recent []string
	for _, refs := range w.publications {
		touched := map[string]bool{}
		for _, r := range refs {
			switch {
			case r.ref == protocol.Events+"main":
				data := blobs[index[r.commit]]
				batch, err := parseEvents([]string{data})
				if err != nil {
					w.fail("batch %s: %v", r.commit, err)
					return
				}
				for _, e := range batch {
					recent = append(recent, fmt.Sprintf("%d %s", e.N, e.Kind))
					if len(recent) > 5 {
						recent = recent[1:]
					}
					if e.N != last+1 {
						w.fail("after event %d, got %v", last, recent)
						return
					}
					last = e.N
					if err := replay.take(e); err != nil {
						w.fail("%v after %v", err, recent)
						return
					}
					for name := range e.Changes {
						touched[name] = true
					}
				}
			case r.isReport():
				name := strings.TrimPrefix(r.ref, protocol.Root)
				data := blobs[index[r.commit]]
				var report any
				if err := json.Unmarshal([]byte(data), &report); err != nil {
					w.fail("reading %s: %v", name, err)
					return
				}
				published[name] = report
				touched[name] = true
			}
		}
		for _, name := range slices.Sorted(maps.Keys(touched)) {
			got, exists := published[name]
			want, known := replay[name]
			if exists != known || !reflect.DeepEqual(got, want) {
				w.fail("%s after %v: published %v, replayed %v", name, recent, got, want)
				return
			}
			w.count("report comparisons")
		}
	}
}

func TestCrashAfterLandingEvent(t *testing.T) {
	t.Parallel()
	o := simulation(2)
	o.crashes, o.crashEventKind = 1, WorkLanded
	w := simulate(t, o)
	if w.seen["crashes at "+WorkLanded] != 1 {
		t.Error("watcher did not stop after publishing the landing")
	}
	for _, wrong := range w.wrong {
		t.Error(wrong)
	}
}

func (r pushed) isReport() bool {
	return strings.HasPrefix(r.ref, protocol.Queue) || strings.HasPrefix(r.ref, protocol.Live) || strings.HasPrefix(r.ref, protocol.Done) || strings.HasPrefix(r.ref, protocol.Hotfixes)
}
