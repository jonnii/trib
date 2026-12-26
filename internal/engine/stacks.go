package engine

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

// askAgain is how long an answer from an adapter lasts if no more work is handed over.
const askAgain = time.Minute

// StackSource says where trib learned what builds on what, if a project uses a tool
// for that. Commits alone don't show it once the lower branch has changed.
type StackSource struct {
	From  string `json:"from"`            // the adapter's name in trib.yaml
	Error string `json:"error,omitempty"` // why there is no newer answer from it
}

// Stacks is what the machine landing work last heard from the adapter.
type Stacks struct {
	StackSource
	On map[string]string `json:"on,omitempty"` // for each branch the tool knows, what it builds on
}

// askStacks asks a project's adapter what each branch builds on.
func (r Repo) askStacks(ctx context.Context, name, target string, branches []string) (map[string]string, error) {
	var answer adapter.StacksAnswer
	err := r.askAdapter(ctx, "trib-stacks-"+name, adapter.StacksRequest{
		Version: adapter.Version, Ask: "stacks", Remote: remoteName, Target: target, Branches: branches}, &answer)
	if err != nil {
		return nil, err
	}
	on := map[string]string{}
	for _, b := range answer.Branches {
		if slices.Contains(branches, b.Name) {
			on[b.Name] = b.On
		}
	}
	return on, nil
}

// learn asks the project's adapters for what they know about the work.
func (l *lander) learn(ctx context.Context, head string, u *unlanded, requests []Request) error {
	config, err := l.repo.config(head)
	if err != nil {
		return nil // whoever needs the rest of it says so
	}
	l.learnStacks(ctx, config, u, requests)
	return l.learnPulls(ctx, config, u, requests)
}

// learnStacks asks the project's adapter what builds on what, if the last answer is
// old or doesn't cover some of the work. Without an answer, trib goes by the last one,
// and then by the commits, so that trouble with a tool doesn't stop work from landing.
func (l *lander) learnStacks(ctx context.Context, config *Config, u *unlanded, requests []Request) {
	name := config.Adapters.Stacks
	if name == "" {
		l.report.Stacks = nil
		return
	}
	if l.report.Stacks != nil && l.report.Stacks.From == name && !l.askStacks.due(requests, askAgain) {
		return
	}
	s := &Stacks{From: name}
	if len(u.tips) > 0 {
		branches := u.branches()
		var err error
		if s.On, err = l.repo.askStacks(ctx, name, l.branch, branches); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.Error = err.Error()
			was := l.report.Stacks
			if was != nil && was.From == name {
				s.On = was.On
			}
			if was == nil || was.Error != s.Error {
				fmt.Fprintf(l.out, "can't ask %s what builds on what: %v\n", name, err)
			}
		}
	}
	l.report.Stacks = s
	l.askStacks.asked(requests)
}

// unlanded is the work that a branch doesn't have, by name and by commit.
type unlanded struct {
	branchTips []tip // the same scan used to build the dependency graph
	target     string
	tips       map[string]string          // the newest commit of each branch
	of         map[string]string          // the branch of what was handed over before that went on, by name
	passed     map[string]bool            // which of that doesn't hold up the rest of its branch
	asks       map[string]RequestID       // request ID by submitted commit
	work       []workCommit               // a commit comes before its parents
	commits    map[string]workCommit      // the same by commit
	parents    map[string][]string        // of each commit
	below      map[string]map[string]bool // every commit that one leads to, itself included
}

func (r Repo) unlanded(target, head string) (*unlanded, error) {
	tips, err := r.tips(head)
	if err != nil {
		return nil, err
	}
	scan := queueScan{tips: tips}
	if !isHotfixBranch(target) {
		markers, err := r.markers(target)
		if err != nil {
			return nil, err
		}
		if err := scan.includeEarlier(r, target, head, markers); err != nil {
			return nil, err
		}
	}
	return r.indexTips(target, head, scan)
}

// Earlier requests are ancestors of physical tips and add no history.
func (scan *queueScan) readWork(r Repo, target, head string) error {
	if scan.commits != nil {
		return nil
	}
	var tips []string
	for _, t := range scan.tips {
		if t.branch != target && t.of == "" {
			tips = append(tips, t.sha)
		}
	}
	if len(tips) > 0 {
		slices.Sort(tips)
		work, err := r.work(head, slices.Compact(tips)...)
		if err != nil {
			return err
		}
		scan.work = work
	}
	scan.commits = make(map[string]workCommit, len(scan.work))
	for _, c := range scan.work {
		scan.commits[c.sha] = c
	}
	return nil
}

func (r Repo) indexTips(target, head string, scan queueScan) (*unlanded, error) {
	if err := scan.readWork(r, target, head); err != nil {
		return nil, err
	}
	u := &unlanded{branchTips: scan.tips, target: target, tips: map[string]string{}, of: map[string]string{}, asks: map[string]RequestID{}, work: scan.work, commits: scan.commits, parents: map[string][]string{}, below: map[string]map[string]bool{}}
	for _, tip := range scan.tips {
		if tip.branch != target {
			u.tips[tip.branch] = tip.sha
			if tip.of != "" {
				u.of[tip.branch] = tip.of
			}
		}
	}
	for _, q := range scan.requests {
		u.asks[q.SHA] = q.id()
	}
	for _, c := range u.work {
		u.parents[c.sha] = c.parents
	}
	return u, nil
}

// reach returns the commits that one leads to and the target doesn't have.
func (u *unlanded) reach(commit string) map[string]bool {
	if seen, ok := u.below[commit]; ok {
		return seen
	}
	seen := reachable(u.parents, commit)
	u.below[commit] = seen
	return seen
}

// reachable stops at the edges of the history Git selected.
func reachable(parents map[string][]string, commit string) map[string]bool {
	seen, next := map[string]bool{commit: true}, []string{commit}
	for len(next) > 0 {
		for _, p := range parents[next[0]] {
			if _, ok := parents[p]; ok && !seen[p] {
				seen[p] = true
				next = append(next, p)
			}
		}
		next = next[1:]
	}
	return seen
}

// orderedWork visits reachable commits in topological order, with children
// before parents. It collects positions only for included commits.
func (u *unlanded) orderedWork(tip string, exclude map[string]bool) iter.Seq[workCommit] {
	return func(yield func(workCommit) bool) {
		var positions []int
		for sha := range u.reach(tip) {
			if c, ok := u.commits[sha]; ok && !exclude[sha] {
				positions = append(positions, c.at)
			}
		}
		slices.Sort(positions)
		for _, at := range positions {
			if !yield(u.work[at]) {
				return
			}
		}
	}
}

// finished returns the last commit of the work on a branch. That is the newest, except
// that announcing work and giving it up put empty ones on top.
func (u *unlanded) finished(branch string) string {
	tip := u.tips[branch]
	for u.commits[tip].says() {
		below := u.parents[tip][0]
		if _, ok := u.parents[below]; !ok {
			break
		}
		tip = below
	}
	return tip
}

// has says whether some work includes all that is on a branch.
func (u *unlanded) has(work, branch string) bool {
	below := u.reach(work)
	return below[u.tips[branch]] || below[u.finished(branch)]
}

// inPlace orders work by when it was handed over. Work that has been handed back since has
// the place that its branch had then.
func inPlace(requests []Request, places map[string]time.Time) []Request {
	place := func(q Request) time.Time {
		if first, ok := places[q.work()]; ok && first.Before(q.Time) {
			return first
		}
		return q.Time
	}
	requests = slices.Clone(requests)
	slices.SortStableFunc(requests, func(a, b Request) int { return place(a).Compare(place(b)) })
	return requests
}

// inOrder puts work after what it is built on, and otherwise leaves the order alone.
func (u *unlanded) inOrder(requests []Request) []Request {
	var sorted []Request
	seen := map[string]bool{}
	var add func(q Request)
	add = func(q Request) {
		if seen[q.SHA] {
			return
		}
		seen[q.SHA] = true
		for _, below := range requests {
			if _, ok := u.tips[below.Branch]; ok && !seen[below.SHA] && u.has(q.SHA, below.Branch) {
				add(below)
			}
		}
		sorted = append(sorted, q)
	}
	for _, q := range requests {
		add(q)
	}
	return sorted
}

// behind returns the branch below some work: one that was handed over and that the work
// contains, or one that a stack adapter names. The tip of that can have changed, or it
// wasn't handed over yet.
func (u *unlanded) behind(q Request, s *Stacks, explicit bool) string {
	if parent := u.nearest(q.Branch, true); parent != "" {
		return parent
	}
	if s == nil {
		return ""
	}
	seen := map[string]bool{q.Branch: true}
	parent := ""
	for on := s.On[q.work()]; on != "" && on != u.target && u.tips[on] != ""; on = s.On[on] {
		// Ignore cyclic metadata and edges contradicting Git ancestry.
		if seen[on] || u.has(u.tips[on], q.Branch) {
			return ""
		}
		seen[on] = true
		if parent == "" && (explicit || !u.has(q.SHA, on)) {
			parent = on
		}
	}
	return parent
}

// waitsFor says what some work has to wait for before trib may try it, if anything: a
// branch below it, or an approval.
func (l *lander) waitsFor(u *unlanded, config *Config, head string, q Request) (*Verdict, error) {
	on := u.behind(q, l.report.Stacks, config.Adapters.Stacks != "")
	// A rewritten or withdrawn parent disappears from the submitted ancestry.
	// Keep the dependency until the original base lands or the child is replaced.
	base := ""
	old := verdict(l.report.Behind, q.id())
	if old == nil || old.Base == "" {
		old = verdict(l.report.Joined, q.id())
	}
	if old != nil && old.Base != "" && !isHotfixBranch(old.BlockedBy) && u.asks[old.Base] == "" {
		if _, pending := u.commits[old.Base]; pending {
			on, base = strings.TrimSuffix(old.BlockedBy, earlierName("", old.Base)), old.Base
			if tip := u.tips[on]; tip == "" || !u.reach(tip)[base] || u.reach(tip)[q.SHA] {
				return &Verdict{BlockedBy: on, Base: base, Restack: true,
					Why: fmt.Sprintf("it still includes %s from %s. Restack this branch and run trib land again", short(base), on)}, nil
			}
		}
	}
	if on == "" {
		return l.approval(u, config, head, q)
	}
	why := "it builds on " + on
	if id := u.asks[u.tips[on]]; id == "" {
		if u.has(q.SHA, on) {
			why += ", which isn't handed over. Run trib land on " + on + " first"
		} else {
			why += ", which has commits that this doesn't and isn't handed over. Hand it over first, then restack this branch"
		}
	} else if v := verdict(l.report.Behind, id); verdict(l.report.Returned, id) != nil || v != nil && v.Refused {
		why += ", which was handed back"
	} else {
		why += ", which lands first"
	}
	if u.reach(q.SHA)[u.tips[on]] && u.of[on] != q.work() {
		base = u.tips[on]
	}
	return &Verdict{Why: why, BlockedBy: on, Base: base}, nil
}

// foundations returns the work that each piece builds on, all the way down, by commit.
func (u *unlanded) foundations(requests []Request) map[string][]Request {
	at := map[string][]Request{} // the work that ends at a commit
	for _, q := range requests {
		if isHotfixBranch(q.Branch) {
			continue // whatever has a hotfix takes its place
		}
		at[q.SHA] = append(at[q.SHA], q)
		if done := u.finished(q.Branch); done != q.SHA && u.tips[q.Branch] == q.SHA {
			at[done] = append(at[done], q)
		}
	}
	below := map[string][]Request{}
	for _, q := range requests {
		reach := u.reach(q.SHA)
		for commit := range reach {
			for _, p := range at[commit] {
				// Two branches can end in the same work, and differ only in what trib put on top.
				same := !reach[p.SHA] && u.reach(p.SHA)[u.finished(q.Branch)]
				if p.SHA != q.SHA && !same && !contains(below[q.SHA], p.SHA) {
					below[q.SHA] = append(below[q.SHA], p)
				}
			}
		}
	}
	return below
}

// joins says whether work can be tried in the same run as all that it builds on, instead
// of after that. behind is the other work that has to wait.
func (l *lander) joins(u *unlanded, q Request, v *Verdict, behind []Verdict) bool {
	on := v.BlockedBy
	if on == "" || v.Restack || l.hotfix != "" || q.consolidated() || u.asks[u.tips[on]] == "" || !u.has(q.SHA, on) {
		return false
	}
	return len(l.below[q.SHA]) > 0 && !slices.ContainsFunc(l.below[q.SHA], func(p Request) bool {
		return p.consolidated() || isHotfixBranch(p.Branch) || verdict(behind, p.id()) != nil ||
			verdict(l.report.Returned, p.id()) != nil || verdict(l.report.Held, p.id()) != nil ||
			verdict(l.report.Probing, p.id()) != nil
	})
}

// stands says whether all that some work builds on is on the branch or among other work.
// Otherwise merging it would bring that along unseen.
func (l *lander) stands(q Request, among []Request) bool {
	return !slices.ContainsFunc(l.below[q.SHA], func(p Request) bool { return !contains(among, p.SHA) })
}

// standing leaves out work whose foundations aren't in there. That has to come first.
func (l *lander) standing(work []Request) (left []Request) {
	for _, q := range work {
		if l.stands(q, left) {
			left = append(left, q)
		}
	}
	return left
}

// holdBack finds the work that has to wait. Requests come after what they build on.
func (l *lander) holdBack(u *unlanded, head string, requests []Request) error {
	config, err := l.repo.config(head)
	if err != nil {
		config = &Config{} // whoever needs it says so, and what mends it can land
	}
	u.passBy(&l.report, requests)
	var behind, joined []Verdict
	l.below = u.foundations(requests)
	gateWait := map[RequestID]time.Duration{}
	for _, q := range requests {
		if verdict(l.report.Returned, q.id()) != nil {
			continue
		}
		var err error
		v := l.report.Pause.closedTo(q)
		if v == nil {
			v, err = l.waitsFor(u, config, head, q)
		}
		if err == nil && v == nil {
			v, err = l.makesWay(u, head, q)
		}
		if err != nil {
			return err
		}
		now := time.Now()
		if v != nil && l.joins(u, q, v, behind) {
			base := v.Base
			if base == "" && u.of[v.BlockedBy] != q.work() {
				base = u.finished(v.BlockedBy)
			}
			joined = append(joined, Verdict{Request: q.id(), BlockedBy: v.BlockedBy, Base: base})
			if v, err = l.approval(u, config, head, q); err == nil && v == nil {
				v, err = l.makesWay(u, head, q)
			}
			if err != nil {
				return err
			}
		} else {
			delete(l.below, q.SHA) // it waits for all of that anyway, or for none of it
		}
		was := verdict(l.report.Behind, q.id())
		same := was != nil && v != nil && was.Why == v.Why && was.BlockedBy == v.BlockedBy
		total := l.report.GateWait[q.id()]
		// waitsFor distinguishes dependencies by BlockedBy. An unchanged
		// gate keeps its original start without publishing on every poll.
		if was != nil && was.BlockedBy == "" && !same && !was.Time.IsZero() {
			total += max(0, now.Sub(was.Time))
		}
		if total > 0 {
			gateWait[q.id()] = total
		}
		if v == nil {
			continue
		}
		v.Request, v.Time = q.id(), now
		if v.Refused {
			l.keepPlace(q)
		}
		if same {
			v.Time = was.Time
		} else {
			fmt.Fprintf(l.out, "%s from %s waits: %s\n", short(q.SHA), q.Branch, v.Why)
		}
		behind = append(behind, *v)
	}
	l.report.Behind, l.report.Joined, l.report.GateWait = behind, joined, gateWait
	return nil
}

// restacking ends what trib says about work that may be better off restacked than merged.
const restacking = "instead of merging into it"

// restack is what to add about work that conflicts. If the branch below it changed and
// then landed, the work still has the old commits, and those are what conflicts. Merging
// would mean sorting that out by hand.
func (l *lander) restack(q Request) string {
	s := l.report.Stacks
	if s == nil {
		return ""
	}
	on := s.On[q.work()]
	if on == "" || on == l.branch {
		return ""
	}
	return fmt.Sprintf(". It was built on %s. If that changed since, restack this with %s, %s", on, s.From, restacking)
}
