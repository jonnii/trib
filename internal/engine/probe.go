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

	done chan struct{} // closed once the rest is known
	stop *Stop
	// recovered says that the check failed there once and then passed. The work may only
	// have failed because of what is over now, so it gets another try.
	recovered bool
	err       error
	stopped   bool // because Watch ends, so there is no answer
}

const (
	makingSure = "; making sure that it isn't because of the environment"
	// probeTries is how often a probe is tried if its check can't run.
	probeTries = 3
)

// quickest returns the check that usually takes the least time.
func quickest(checks []plannedCheck) plannedCheck {
	return slices.MinFunc(checks, func(a, b plannedCheck) int {
		if (a.typical == 0) != (b.typical == 0) {
			return cmp.Compare(b.typical, a.typical) // it isn't known for one of them
		}
		return cmp.Compare(a.typical, b.typical)
	})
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
		return l.startProbe(ctx, &probe{commit: head, check: quickest(passed)}), nil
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
	side := newTrib(l.repo, apart(l.backend), l.out) // so that landing doesn't wait for it
	side.live = l.live
	if l.watching != nil {
		ctx = l.watching // the turn that starts a probe is over long before that is
	}
	whole := ctx
	ctx, p.cancel = context.WithCancel(ctx)
	p.done = make(chan struct{})
	l.probes = append(l.probes, p)
	l.searches.wg.Go(func() {
		defer l.probed.ring()
		defer close(p.done)
		defer p.cancel()
		for try := 1; ; try++ {
			p.stop, p.recovered, p.err = side.environment(ctx, p.commit, l.stage, func(c plannedCheck) bool {
				return c.name == p.check.name && c.Equal(p.check.Check)
			})
			if p.err == nil || ctx.Err() != nil || try == probeTries {
				break
			}
			fmt.Fprintf(l.out, "can't run %s on %s: %v\n", p.check.name, short(p.commit), p.err)
			select {
			case <-ctx.Done():
			case <-time.After(l.every):
			}
		}
		p.stopped = whole.Err() != nil
	})
	return p
}

// holdFor keeps work out of line until a probe has an answer.
func (l *lander) holdFor(p *probe, v Verdict) {
	p.work = append(p.work, v)
	v.Why += makingSure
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
		if p.err != nil && !withdrawn {
			// The work did fail. Putting it back in line would have it fail and wait for
			// this again and again, ahead of everything else.
			if p.head != "" {
				l.examined = "" // ask again for other work
			}
			for i := range p.work {
				p.work[i].Why += fmt.Sprintf("; trib couldn't find out whether that is because of the environment, since %s didn't run on %s: %v",
					p.check.name, short(p.commit), p.err)
			}
		}
		if p.recovered {
			fmt.Fprintf(l.out, "%s failed on %s and then passed, so what failed for that is tried again\n", p.check.name, short(p.commit))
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

// unfinished says which checks were stopped because others had failed.
func unfinished(checks []string) string {
	if len(checks) == 0 {
		return ""
	}
	return "; trib stopped " + strings.Join(checks, ", ") + " early because of that"
}
