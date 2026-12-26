package engine

import (
	"fmt"
	"slices"
)

// A group can be tried ahead of its turn: on top of work that is still being checked, as
// if that had landed already. If it does land, the branch has the same files that the
// group was tried on, so what passed counts. If not, all of that was for nothing. So it only
// gets workers that landing leaves idle, and trib only does that while most batches pass.

// aheadOf is the work that a group builds on, until that has landed.
type aheadOf struct {
	tips []string      // that work
	base string        // the files that the branch has once it has landed
	turn chan struct{} // closed as soon as the group's checks are as urgent as others
}

// recently is how many batches trib looks back at.
const recently = 8

// record remembers whether a batch passed.
func (g *groups) record(passed bool) {
	g.recent = append(g.recent, passed)
	g.recent = g.recent[max(0, len(g.recent)-recently):]
}

// promising says whether at least three in four batches passed lately.
func (g *groups) promising() bool {
	failed := 0
	for _, passed := range g.recent {
		if !passed {
			failed++
		}
	}
	return 4*failed <= len(g.recent)
}

// DefaultAheadMin is the minimum useful successor on a new watcher.
const DefaultAheadMin = 6

func (g *groups) rememberSize(n int) {
	const window = 20
	g.landedSizes = append(g.landedSizes, n)
	g.landedSizes = g.landedSizes[max(0, len(g.landedSizes)-window):]
}

// threshold rounds an even sample's median up. Split groups and the
// size of a speculative attempt never enter this history.
func (g *groups) threshold() int {
	floor := g.aheadMin
	if floor == 0 {
		floor = DefaultAheadMin
	}
	sizes := slices.Clone(g.landedSizes)
	n := len(sizes)
	if n == 0 {
		return floor
	}
	slices.Sort(sizes)
	return max(floor, (sizes[(n-1)/2]+sizes[n/2]+1)/2)
}

// settle finds out what became of the work that groups build on. Those whose turn has
// come are like any other group from now on.
func (g *groups) settle(head string, waiting []Request) error {
	tree := ""
	alive := func(sha string) bool {
		return contains(waiting, sha) && !slices.Contains(g.batch.suspects, sha) && !slices.Contains(g.batch.cleared, sha) &&
			(slices.Contains(g.ready, sha) || slices.ContainsFunc(g.running, func(r *group) bool { return r.ahead == nil && contains(r.work, sha) }))
	}
	var gone []*group
	for _, r := range g.running {
		if r.ahead == nil {
			continue
		}
		if tree == "" {
			var err error
			if tree, err = g.repo.tree(head); err != nil {
				return err
			}
		}
		if tree == r.ahead.base {
			close(r.ahead.turn)
			r.ahead, r.head, r.run.Base = nil, head, head
			for _, c := range r.checks {
				if g.passes(head, c) {
					r.sound = append(r.sound, c)
				}
			}
			fmt.Fprintf(g.out, "%s builds on %s now\n", describe(r.work), short(head))
		} else if slices.ContainsFunc(r.ahead.tips, func(sha string) bool { return !alive(sha) }) {
			gone = append(gone, r)
		}
	}
	for _, r := range gone {
		r.stop()
		<-r.done
		g.running = slices.DeleteFunc(g.running, func(o *group) bool { return o == r })
		fmt.Fprintf(g.out, "gave up on %s, because what it was tried on top of didn't land like that\n", describe(r.work))
		g.end(r, RunPostponed, "the work it was tried on top of didn't land like that")
	}
	return nil
}

// goAhead starts one group on top of what is about to land, or else of the only group that
// runs. Several that run beside each other land together, on files that nobody has yet.
func (g *groups) goAhead(head string, work []Request, related [][]Request) error {
	if !g.ahead || len(related) == 0 || !g.promising() || len(g.split)+len(g.alone)+len(g.batch.suspects)+len(g.batch.cleared) > 0 ||
		slices.ContainsFunc(g.running, func(r *group) bool { return r.ahead != nil || r.why != nil }) {
		return nil
	}
	need := 1
	if !g.parallel {
		need = g.threshold()
		if len(related) < need || g.batch.most() < need || g.recovering || len(g.report.Probing) > 0 {
			return nil
		}
	}
	var below merging
	switch {
	case len(work) > 0:
		below = merging{lander: g.lander, head: head}
		for _, q := range work {
			if err := below.add(q); err != nil {
				return err
			}
		}
	case len(g.running) == 1 && (!g.parallel || g.most == 1) && g.running[0].head == head:
		r := g.running[0]
		if !g.parallel {
			select {
			case <-r.done:
				return nil
			default:
			}
			if pool, ok := g.backend.(*Pool); ok && (len(r.checks) == 0 || !pool.spareFor(StageName(r.checks[0].kind))) {
				return nil
			}
		}
		below = merging{tip: r.tip, work: r.work, trees: r.trees}
	}
	if len(below.work) == 0 {
		return nil
	}
	m, _, err := g.fill(merging{lander: g.lander, head: below.tip, on: below.work}, related)
	if err != nil || len(m.work) < need {
		return err
	}
	on := &aheadOf{base: below.tree(), turn: make(chan struct{})}
	for _, q := range below.work {
		on.tips = append(on.tips, q.SHA)
	}
	run := g.newRun(g.source(m.work), head)
	return g.beginOn(on, m, nil, run, nil)
}
