package engine

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// A probe finds out whether it is the environment that fails some work, by running a check
// that failed on a commit that passed it before. The work is set aside until then, and what
// is behind it in line gets checked meanwhile.
type probe struct {
	commit  string // passed the check before
	check   plannedCheck
	head    string    // the commit that is broken, if this is about the branch and not the work
	work    []Verdict // is handed back with these unless the line has to stop
	started time.Time
	cancel  context.CancelFunc
	proven  bool // the check passed for something else since then

	done chan struct{} // closed once the rest is known
	stop *Stop
	err  error
}

const makingSure = "; making sure that it isn't because of the environment"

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
	side.live, side.aside = l.live, true
	ctx, p.cancel = context.WithCancel(ctx)
	p.started, p.done = time.Now(), make(chan struct{})
	l.probes = append(l.probes, p)
	l.searches.wg.Go(func() {
		defer l.probed.ring()
		defer close(p.done)
		defer p.cancel()
		p.stop, p.err = side.environment(ctx, p.commit, l.stage, func(c plannedCheck) bool {
			return c.name == p.check.name && c.Check.Equal(p.check.Check)
		})
	})
	return p
}

// setAside keeps work out of line until a probe has an answer.
func (l *lander) setAside(p *probe, v Verdict) {
	p.work = append(p.work, v)
	v.Why += makingSure
	l.report.Probing = append(l.report.Probing, v)
}

// proves takes in that checks passed which began to run at some time. Those didn't fail
// because of the environment before that, so nobody has to wait for a probe.
func (l *lander) proves(since time.Time, checks []plannedCheck) {
	for _, p := range l.probes {
		p.proven = p.proven || p.head == "" && !p.started.After(since) && slices.ContainsFunc(checks, func(c plannedCheck) bool {
			return c.name == p.check.name && c.Check.Equal(p.check.Check)
		})
	}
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
		if answered && p.stop != nil && !p.proven {
			return p.stop, nil
		}
		had := len(p.work)
		p.work = slices.DeleteFunc(p.work, func(v Verdict) bool { _, ok := l.about[v.Request]; return !ok })
		withdrawn := had > 0 && len(p.work) == 0 && p.head == ""
		if !answered && !p.proven && !withdrawn {
			continue
		}
		p.cancel()
		l.probes = slices.DeleteFunc(l.probes, func(o *probe) bool { return o == p })
		l.report.Probing = slices.DeleteFunc(l.report.Probing, func(v Verdict) bool { return verdict(p.work, v.Request) != nil })
		if p.err != nil && !p.proven && !withdrawn {
			if p.head != "" {
				l.examined = "" // ask again
			}
			return nil, p.err // the work is in line again
		}
		for _, v := range p.work {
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
