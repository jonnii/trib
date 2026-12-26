package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A probe finds out whether it is the environment that fails some work, by running a check
// that failed on a commit that passed it before. The work is set aside until then, and what
// is behind it in line gets checked meanwhile.
type probe struct {
	commit string // passed the check before
	check  plannedCheck
	head   string    // the commit that is broken, if this is about the branch and not the work
	work   []Verdict // is handed back with these unless the line has to stop
	cancel context.CancelFunc

	why    string     // what is added to why the work failed, while it waits
	second *secondTry // if it starts with trying the work once more

	done chan struct{} // closed once the rest is known
	stop *Stop
	// recovered says that the check failed there once and then passed. The work may only
	// have failed because of what is over now, so it gets another try.
	recovered          bool
	retrySharedFailure bool // several checks reported the same error before the probe
	err                error
	stopped            bool // because Watch ends, so there is no answer
}

const (
	makingSure = "; making sure that it isn't because of the environment"
	// probeTries is how often a probe is tried if its check can't run.
	probeTries = 3
)

const tryingAgain = "; trying that once more, while other work goes on"

// waitsForSecond is how long a run can take for a failure in it to be made sure of right
// away. That is less trouble than checking the work anew because other work landed meanwhile.
const waitsForSecond = 30 * time.Second

// A secondTry finds out whether work fails again, since nobody should have to look into a
// fluke.
type secondTry struct {
	trib *Trib    // has what it found out
	f    *failure // nil if it passed
	// others says that not only what failed the first time did.
	others bool
}

// quickest returns the check that usually takes the least time.
func quickest(checks []plannedCheck) plannedCheck {
	return slices.MinFunc(checks, func(a, b plannedCheck) int {
		if (a.typical == 0) != (b.typical == 0) {
			return cmp.Compare(b.typical, a.typical) // it isn't known for one of them
		}
		return cmp.Compare(a.typical, b.typical)
	})
}

// The same error on different inputs can mean a shared service was down
// until just before the probe ran. Allow another landing attempt after the
// usual two failures, but don't keep retrying the same broken inputs.
func (h checkHistory) sharedFailure(checks []plannedCheck) bool {
	if len(checks) < 2 {
		return false
	}
	first := checks[0].key
	output := h.failed[first].output
	if strings.TrimSpace(output) == "" {
		return false
	}
	distinct := false
	for _, c := range checks {
		f := h.failed[c.key]
		if f.count > 2 || f.output != output {
			return false
		}
		distinct = distinct || c.key != first
	}
	return distinct
}

// suspectEnvironment starts looking into checks that failed with some work, or returns nil
// if there is nothing to find out. before are those that the branch fails without it too.
//
// One check is enough. If it passes where it did before, the work fails it by itself,
// whatever is behind the other failures. If it doesn't, nothing can land.
func (l *lander) suspectEnvironment(ctx context.Context, head string, failed []plannedCheck, before []string) (*probe, error) {
	var passed, others []plannedCheck
	for _, c := range failed {
		if slices.Contains(before, c.name) {
			others = append(others, c)
		} else if l.passes(head, c) {
			passed = append(passed, c)
		}
	}
	if len(passed) > 0 {
		return l.startProbe(ctx, &probe{commit: head, check: quickest(passed),
			retrySharedFailure: len(before) == 0 && l.history.sharedFailure(failed)}), nil
	}
	if len(others) == 0 {
		return nil, nil
	}
	if l.examined == head {
		// Other work may be waiting for the answer already.
		if i := slices.IndexFunc(l.probes, func(p *probe) bool { return p.head == head }); i >= 0 {
			return l.probes[i], nil
		}
		return nil, nil
	}
	good, err := l.verified(head)
	if err != nil || good == "" || good == head {
		return nil, err
	}
	l.examined = head
	return l.startProbe(ctx, &probe{commit: good, check: quickest(others), head: head}), nil
}

func (l *lander) startProbe(ctx context.Context, p *probe) *probe {
	p.why = makingSure
	side := l.independentChecks(apart(l.backend))
	return l.beside(ctx, p, func(ctx context.Context) { l.look(ctx, side, p) })
}

// look runs the check where it passed before. Whoever made the work waits for only that, so
// it gets the next free worker.
func (l *lander) look(ctx context.Context, side *Trib, p *probe) {
	side.backend = inHurry(l.backend)
	p.err = l.insist(ctx, p, func() (err error) {
		matched := false
		p.stop, p.recovered, err = side.environment(ctx, p.commit, l.stage, func(c plannedCheck) bool {
			if c.name != p.check.name || !c.Equal(p.check.Check) {
				return false
			}
			matched = true
			return true
		})
		if err == nil && !matched {
			p.retrySharedFailure = false // the base lacks a comparable check
		}
		return err
	})
}

// insist tries again if checks can't run, up to probeTries times.
func (l *lander) insist(ctx context.Context, p *probe, run func() error) error {
	for try := 1; ; try++ {
		err := run()
		if err == nil || ctx.Err() != nil || try == probeTries {
			return err
		}
		fmt.Fprintf(l.out, "can't run checks on %s: %v\n", short(p.commit), err)
		select {
		case <-ctx.Done():
		case <-time.After(l.every):
		}
	}
}

// canWait says whether some work can be tried once more beside the line. trib's own work
// can't, since everything else depends on that.
func (l *lander) canWait(a *attempt) bool {
	return l.hotfix == "" && l.report.Stopped == nil && len(a.work) == 1 && !a.work[0].special()
}

// tryAgain does that for work that failed by itself.
func (l *lander) tryAgain(ctx context.Context, a *attempt, tip string, checks []plannedCheck, f *failure) *probe {
	fmt.Fprintf(l.out, "%s failed, making sure while other work goes on\n", short(a.work[0].SHA))
	checks = slices.Clone(checks)
	for i := range checks {
		checks[i].beside = true
	}
	first := names(f.checks)
	p := &probe{commit: a.head, why: tryingAgain, second: &secondTry{}}
	side := l.parallelChecks(apart(l.backend))
	side.grace = l.grace
	p.second.trib = side
	// With only one check, we already know what to compare. Run it
	// on the base between the two attempts. Otherwise both can fail
	// during an outage that ends just before the base is checked.
	var base *Trib
	if len(checks) == 1 {
		base = l.independentChecks(apart(l.backend))
		p.check = f.checks[0]
	}
	return l.beside(ctx, p, func(ctx context.Context) {
		if base != nil {
			l.look(ctx, base, p)
			if p.recovered || p.stop != nil {
				p.second.f = f
				return
			}
			if p.err != nil {
				base = nil // still try the work and recheck the base if needed
			}
		}
		var again *failure
		p.err = l.insist(ctx, p, func() (err error) {
			_, again, err = side.confirm(ctx, tip, checks, f, nil)
			return err
		})
		if p.err != nil || again == nil {
			return
		}
		p.second.f = again
		if slices.ContainsFunc(again.checks, func(c plannedCheck) bool { return !slices.Contains(first, c.name) }) {
			// It isn't known whether the branch passes that, so the next try has to tell.
			p.second.others = true
			return
		}
		if base != nil {
			return
		}
		p.check = quickest(again.checks)
		p.retrySharedFailure = side.history.sharedFailure(again.checks)
		l.look(ctx, side, p)
	})
}

// takeIn uses what second tries found out, once no checks run that use the history.
func (l *lander) takeIn() {
	for _, side := range l.learned {
		l.history.learn(side.history)
		for name := range side.stale {
			if l.stale == nil {
				l.stale = map[string]bool{}
			}
			l.stale[name] = true
		}
	}
	l.learned = nil
}

func (l *lander) beside(ctx context.Context, p *probe, find func(context.Context)) *probe {
	whole := l.lasting(ctx) // the turn that starts a probe is over long before that is
	ctx, p.cancel = context.WithCancel(whole)
	p.done = make(chan struct{})
	l.probes = append(l.probes, p)
	l.searches.wg.Go(func() {
		defer l.probed.ring()
		defer close(p.done)
		defer p.cancel()
		find(ctx)
		p.stopped = whole.Err() != nil
	})
	return p
}

// holdFor keeps work out of line until a probe has an answer.
func (l *lander) holdFor(p *probe, v Verdict) {
	p.work = append(p.work, v)
	v.Why += p.why
	l.report.Probing = append(l.report.Probing, v)
}

// settle hands back the work that isn't up against the environment. If the line has to
// stop, it returns that instead and leaves everything as it is.
func (l *lander) settle() (*Stop, error) {
	for _, p := range slices.Clone(l.probes) {
		answered := false
		select {
		case <-p.done:
			answered = true
		default:
		}
		if answered && p.stop != nil {
			return p.stop, nil
		}
		if answered && p.err != nil && p.stopped {
			continue // the next Watch tries the work again
		}
		had := len(p.work)
		p.work = slices.DeleteFunc(p.work, func(v Verdict) bool { _, ok := l.about[v.Request]; return !ok })
		withdrawn := had > 0 && len(p.work) == 0 && p.head == ""
		if !answered && !withdrawn {
			continue
		}
		p.cancel()
		l.probes = slices.DeleteFunc(l.probes, func(o *probe) bool { return o == p })
		l.report.Probing = slices.DeleteFunc(l.report.Probing, func(v Verdict) bool { return verdict(p.work, v.Request) != nil })
		if !answered {
			continue // withdrawn while the probe was still writing its result
		}
		if p.second != nil {
			l.learned = append(l.learned, p.second.trib)
			if p.second.f == nil && p.err == nil {
				for _, v := range p.work {
					fmt.Fprintf(l.out, "%s passed when it was tried again, so it is back in line\n", short(string(v.Request)))
					l.noteUnanswered(v.Request, nil)
				}
				continue
			}
			if p.second.others {
				fmt.Fprintf(l.out, "%s failed the second time, so that work is tried again\n", strings.Join(names(p.second.f.checks), ", "))
				continue
			}
			if f := p.second.f; f != nil {
				for i := range p.work {
					v := &p.work[i]
					v.Why, v.Log, v.Checks = explain(l.branch, p.commit, f.checks, nil)+unfinished(f), tail(f.output), names(f.checks)
					v.Tests = testsOf(f.checks)
				}
			}
		}
		if p.err != nil && !withdrawn {
			if u := untold(p.err); u != nil {
				// If a check can't tell where it passed before, its failure for the work means
				// little either. So that counts as another try without an answer.
				if p.head != "" {
					l.examined = ""
				}
				for _, v := range p.work {
					l.noAnswer(l.about[v.Request], p.commit, u)
				}
				fmt.Fprintf(l.out, "%v on %s, so what failed is tried again\n", u, short(p.commit))
				continue
			}
			// The work did fail. Putting it back in line would have it fail and wait for
			// this again and again, ahead of everything else.
			if p.head != "" {
				l.examined = "" // ask again for other work
			}
			why := fmt.Sprintf("; trib couldn't find out whether that is because of the environment, since %s didn't run on %s: %v",
				p.check.name, short(p.commit), p.err)
			if p.second != nil && p.second.f == nil {
				why = fmt.Sprintf("; trib couldn't try that once more: %v", p.err)
			}
			for i := range p.work {
				p.work[i].Why += why
			}
		}
		if p.recovered {
			fmt.Fprintf(l.out, "%s failed on %s and then passed, so what failed for that is tried again\n", p.check.name, short(p.commit))
			continue
		}
		if p.err == nil && p.retrySharedFailure {
			fmt.Fprintf(l.out, "several checks reported the same error. %s passed on %s, so the work is tried again\n", p.check.name, short(p.commit))
			continue
		}
		for _, v := range p.work {
			v.Time = time.Now()
			if err := l.refuse(v); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}

func (l *lander) dropProbes() {
	for _, p := range l.probes {
		p.cancel()
	}
	l.probes, l.report.Probing = nil, nil
}

// unfinished says which checks have no answer, though others failed.
func unfinished(f *failure) (why string) {
	if len(f.unfinished) > 0 {
		why = "; trib stopped " + strings.Join(f.unfinished, ", ") + " early because of that"
	}
	if f.untold != nil {
		why += "; " + f.untold.Error()
	}
	return why
}
