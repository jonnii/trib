package engine

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
)

// failsWithout says whether a check that failed with the staged files also fails on the
// commit below them, in which case they aren't to blame. verdict is what to say about it.
//
// If both runs have a report, every test that failed has to fail there too. A test that
// was broken before would otherwise hide what the change breaks.
//
// blamed says that it did run there and points to the change.
func (t checkRun) failsWithout(ctx context.Context, c plannedCheck, tests *Tests) (same, blamed bool, verdict string) {
	b, err := t.onBase(c)
	if err != nil {
		return false, false, fmt.Sprintf("couldn't run %s without your change: %v", c.name, err)
	}
	if b == nil {
		return false, false, fmt.Sprintf("%s has no such check, so there is nothing to compare with", short(t.base))
	}
	same = b.key == c.key // the change has nothing that the check sees
	if !same {
		job, err := t.job(ctx, *b, t.base)
		var res Result
		if err == nil {
			res, err = t.backend.Run(ctx, job, io.Discard)
		}
		if err != nil {
			return false, false, fmt.Sprintf("couldn't run %s without your change: %v", c.name, err)
		}
		same = !res.Passed
		if ours, too := tests.failed(), res.Tests.failed(); same && len(ours) > 0 && len(too) > 0 {
			left := slices.DeleteFunc(slices.Clone(ours), func(r TestResult) bool { return slices.ContainsFunc(too, r.same) })
			if len(left) > 0 {
				verdict = fmt.Sprintf("%s passed or didn't run without your change, on %s", listed(testNames(left), len(left)), short(t.base))
				if n := len(ours) - len(left); n > 0 {
					verdict += fmt.Sprintf(", where %d of the others failed too", n)
				}
				return false, true, verdict
			}
		}
	}
	if same {
		return true, false, fmt.Sprintf("it fails without your change too, on %s", short(t.base))
	}
	return false, true, fmt.Sprintf("it passes without your change, on %s", short(t.base))
}

// onBase returns the check as the commit below has it, or nil if that asks something else.
func (t checkRun) onBase(c plannedCheck) (*plannedCheck, error) {
	config, err := t.repo.config(t.base)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(c.kind)
	if err != nil || !slices.Contains(stage.Checks, c.name) {
		return nil, nil // the change added it
	}
	stage.Checks = []string{c.name}
	checks, err := t.planChecks(config, stage, t.base, nil)
	if err != nil || !checks[0].Equal(c.Check) {
		return nil, err
	}
	return &checks[0], nil
}

// excuse ends the output of a commit whose checks failed without the change too, since
// whoever made that would otherwise go looking for a mistake that isn't there.
func (t *Trib) excuse(s *staged, f *failure) {
	if len(f.before) == 0 {
		return
	}
	var ours []string
	for _, name := range names(f.checks) {
		if !slices.Contains(f.before, name) {
			ours = append(ours, name)
		}
	}
	slices.Sort(f.before)
	too := strings.Join(f.before, ", ")
	if len(ours) > 0 {
		fmt.Fprintf(t.out, "nothing was committed. Mend %s first. Your change isn't why %s failed\n", strings.Join(ours, ", "), too)
		return
	}
	fmt.Fprintf(t.out, "nothing was committed, but your change isn't why %s failed", too)
	if s.target != "" {
		if tip, err := t.repo.ref(t.repo.at(s.target)); err == nil && tip != "" {
			if on, err := t.repo.contains(tip, s.head); err == nil && !on {
				fmt.Fprintf(t.out, ". An earlier commit of this branch may be, or %s, or this machine", s.target)
			}
		}
	}
	fmt.Fprintln(t.out, ". Mend that first, or commit with git commit, and trib land has the checks run again elsewhere")
}
