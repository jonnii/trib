package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

// pinpoints says whether a check can find the work to blame for a failed batch much sooner
// than all of the checks can, which every half that passes would have to run.
func pinpoints(c plannedCheck, all []plannedCheck) bool {
	longest := 0.0
	for _, other := range all {
		longest = max(longest, other.typical)
	}
	return c.typical <= quickCheck.Seconds() && scheduler.Quick(c.typical, longest)
}

// narrow finds the first work in a failed batch that the quickest failed check doesn't pass
// with, running only that check on part of the batch each time. It makes a suspect of that
// and of what builds on it. The rest can then land together, once all checks pass for it.
//
// If the check fails even for the first suspect, nothing shows that it can pass at all now.
// Then the others stay in line until that one has been tried by itself, which can find out
// that the environment is to blame. This is only about what to try next, so a wrong answer
// costs time but never lands or hands back anything.
func (l *lander) narrow(ctx context.Context, a *attempt, tip string, checks []plannedCheck) error {
	c := quickest(a.failed)
	among := a.suspects
	if len(among) == 0 {
		among = a.work
	}
	if len(among) < 2 || !pinpoints(c, checks) {
		return nil
	}
	// The merges of the batch are on top of each other, and tip is the last of them.
	out, err := l.repo.git("rev-list", "--first-parent", "--reverse", "-n", fmt.Sprint(len(a.work)), tip)
	if err != nil {
		return err
	}
	merges := strings.Fields(out)
	at := func(i int) int {
		return slices.IndexFunc(a.work, func(q Request) bool { return q.SHA == among[i].SHA })
	}
	passed, failed := -1, len(among)-1 // the last suspect known to pass, and the first known not to
	for failed-passed > 1 {
		mid := (passed + failed) / 2
		ok, err := l.passesAt(ctx, c, merges[at(mid)])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			fmt.Fprintf(l.out, "couldn't look for what broke %s, so trying halves: %v\n", c.name, err)
			return nil
		}
		if ok {
			passed = mid
		} else {
			failed = mid
		}
	}
	first := among[failed]
	fmt.Fprintf(l.out, "%s fails from %s on (%s)\n", c.name, short(first.SHA), first.Branch)
	a.narrowed = true
	a.why += fmt.Sprintf("; %s fails from %s on", c.name, first.Branch)
	a.suspects = []Request{first}
	for _, q := range a.work[at(failed)+1:] {
		if slices.ContainsFunc(l.below[q.SHA], func(p Request) bool { return contains(a.suspects, p.SHA) }) {
			a.suspects = append(a.suspects, q)
		}
	}
	if passed < 0 {
		a.unsure = slices.DeleteFunc(slices.Clone(among), func(q Request) bool { return contains(a.suspects, q.SHA) })
	}
	return nil
}

// passesAt runs one check on part of a batch, unless trib knows the answer.
func (l *lander) passesAt(ctx context.Context, c plannedCheck, commit string) (bool, error) {
	in, err := l.input(c, commit)
	if err != nil {
		return false, err
	}
	c.key, c.evidence, c.once = in.key(c), "", true
	_, err = l.runLanding(ctx, commit, []plannedCheck{c}, nil)
	if _, failed := errors.AsType[*failure](err); failed {
		return false, nil
	}
	return err == nil, err
}
