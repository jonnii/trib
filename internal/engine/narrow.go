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

// finding is what a search for the work to blame found: the first piece of work that a check
// doesn't pass with, by its place in the batch, and whether it passed for any before that.
type finding struct {
	check  string
	at     int
	passes bool
}

// isolate first rules out work that didn't change the failed checks' inputs.
// If a quick check can narrow the list further, try it on earlier merges.
func (t *Trib) isolate(ctx context.Context, batch batchInputs, tip string, failed, checks []plannedCheck) ([]Request, *finding, error) {
	suspects, err := t.suspects(batch, failed)
	if err != nil {
		return nil, nil, err
	}
	c := quickest(failed)
	if !pinpoints(c, checks) {
		return suspects, nil, nil
	}
	among := suspectPositions(batch.work, suspects)
	if len(among) < 2 {
		return suspects, nil, nil
	}
	found, err := t.search(ctx, tip, len(batch.work), among, c)
	return suspects, found, err
}

// search bisects the candidate positions in the merge chain ending at tip.
func (t *Trib) search(ctx context.Context, tip string, size int, among []int, c plannedCheck) (*finding, error) {
	out, err := t.repo.git("rev-list", "--first-parent", "--reverse", "-n", fmt.Sprint(size), tip)
	if err != nil {
		return nil, err
	}
	merges := strings.Fields(out)
	good, bad := -1, len(among)-1 // the last one known to pass, and the first known not to
	for bad-good > 1 {
		mid := (good + bad) / 2
		ok, err := t.passesAt(ctx, c, merges[among[mid]])
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			fmt.Fprintf(t.out, "couldn't look for what broke %s, so trying halves: %v\n", c.name, err)
			return nil, nil
		}
		if ok {
			good = mid
		} else {
			bad = mid
		}
	}
	return &finding{c.name, among[bad], good >= 0}, nil
}

// passesAt runs one check on part of a batch, unless trib knows the answer.
func (t *Trib) passesAt(ctx context.Context, c plannedCheck, commit string) (bool, error) {
	in, err := t.input(c, commit)
	if err != nil {
		return false, err
	}
	c.key, c.evidence, c.once = in.key(c), "", true
	_, err = t.runLanding(ctx, commit, []plannedCheck{c}, nil)
	if _, failed := errors.AsType[*failure](err); failed {
		return false, nil
	}
	return err == nil, err
}

// accuse makes suspects of the work that a search found and of what builds on it. The rest can
// then land together, once all checks pass for it.
//
// If the check failed even for the first one it could, nothing shows that it can pass at all
// now. Then the others stay in line until that one has been tried by itself, which can find
// out that the environment is to blame. This is only about what to try next, so a wrong
// answer costs time but never lands or hands back anything.
func (l *lander) accuse(a *attempt, f *finding) {
	first := a.work[f.at]
	fmt.Fprintf(l.out, "%s fails from %s on (%s)\n", f.check, short(first.SHA), first.Branch)
	among := a.suspects
	if len(among) == 0 {
		among = a.work
	}
	a.narrowed = true
	a.why += fmt.Sprintf("; %s fails from %s on", f.check, first.Branch)
	a.suspects = []Request{first}
	for _, q := range a.work[f.at+1:] {
		if slices.ContainsFunc(l.below[q.SHA], func(p Request) bool { return contains(a.suspects, p.SHA) }) {
			a.suspects = append(a.suspects, q)
		}
	}
	if !f.passes {
		a.unsure = slices.DeleteFunc(slices.Clone(among), func(q Request) bool { return contains(a.suspects, q.SHA) })
	}
}

// suspectPositions says where in the batch the work is that can be to blame.
func suspectPositions(work, suspects []Request) (at []int) {
	for i, q := range work {
		if len(suspects) == 0 || contains(suspects, q.SHA) {
			at = append(at, i)
		}
	}
	return at
}
