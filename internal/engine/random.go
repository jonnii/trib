package engine

import (
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/jonnii/trib/internal/protocol"
)

// A check that fails twice can still be one that fails at random, above all on a slow machine.
// Before anybody is blamed it runs some more on the same files, until it has passed once.

// mostTries is how often a check runs on the same files before its failure counts as certain.
const mostTries = 4

// tries is how a check did in several runs on the same files.
type tries struct {
	runs, failed int
	// passed and broken are the tests that did so in any of the runs.
	passed, broken map[[2]string]bool
	unnamed        bool // a run failed without saying which test did
}

func (n *tries) add(passed bool, tests *Tests) {
	if n.passed == nil {
		n.passed, n.broken = map[[2]string]bool{}, map[[2]string]bool{}
	}
	n.runs++
	if tests != nil {
		for _, r := range tests.Results {
			if r.State == TestPassed {
				n.passed[[2]string{r.Group, r.Name}] = true
			}
		}
	}
	if passed {
		return
	}
	n.failed++
	failed := tests.failed()
	n.unnamed = n.unnamed || len(failed) == 0
	for _, r := range failed {
		n.broken[[2]string{r.Group, r.Name}] = true
	}
}

// random says whether the check gave different answers. It did too if it failed each time, but
// every test that failed also passed.
func (n *tries) random() bool {
	if n.failed == 0 || n.failed < n.runs {
		return n.failed > 0
	}
	if n.unnamed {
		return false
	}
	for test := range n.broken {
		if !n.passed[test] {
			return false
		}
	}
	return true
}

// again says whether another run can still tell more. One that hangs takes too long for that.
func (n *tries) again(last Result) bool {
	return !last.Passed && last.Late == 0 && n.runs < mostTries && !n.random()
}

func (n *tries) String() string {
	if n.failed == n.runs {
		return fmt.Sprintf("failed all %d times", n.runs)
	}
	return fmt.Sprintf("failed %d of %d times", n.failed, n.runs)
}

// seenRandom says whether this has seen a check fail and then pass on the same files.
func (r *reporter) seenRandom(c plannedCheck) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.report.Flaky, func(f Flake) bool { return f.Check == c.name && f.Key == c.key })
}

// failsAgain runs a check some more that failed twice with the staged files and passes without
// them. If it passes after all, that is the result, with how often it failed noted for the evidence.
func (t checkRun) failsAgain(ctx context.Context, c plannedCheck, job Job, first Result) (Result, string, error) {
	n := &tries{}
	n.add(false, first.Before)
	n.add(false, first.Tests)
	// Neither what earlier runs left nor a second opinion within the run.
	job.Keep, job.Sure, job.Forget, job.Doubt = false, false, false, nil
	last, failed := first, []Result{{Tests: first.Before, Run: first.Run / 2}, {Tests: first.Tests, Run: first.Run / 2}}
	for n.again(last) {
		res, err := t.runForgiving(ctx, t.backend, c, job, io.Discard)
		if err != nil {
			return first, "", err
		}
		n.add(res.Passed, res.Tests)
		if last = res; !res.Passed {
			failed = append(failed, res)
		}
	}
	verdict := fmt.Sprintf("it %s with your change", n)
	switch {
	case last.Passed:
		for _, f := range failed {
			was := c
			was.tests, was.took = f.Tests, f.Run
			t.history.recordFailure(was, "")
		}
		return last, verdict + ", so it fails at random. That counts as a pass, but your change may be why it is random", nil
	case n.random():
		verdict += ", but not because of the same tests each time, so they fail at random"
	}
	if known := t.knownRandom(c.name, first.Tests.failed()); len(known) > 0 {
		verdict += fmt.Sprintf(". trib has seen %s fail at random before", listed(testNames(known), len(known)))
	}
	return first, verdict, nil
}

// knownRandom returns those of some tests that trib watch saw fail and then pass on the same files.
func (t *Trib) knownRandom(check string, tests []TestResult) (known []TestResult) {
	var book TestBook
	if len(tests) == 0 || t.repo.readReport(protocol.TestsOf(t.mutes.target()), &book) != nil {
		return nil
	}
	for _, c := range book.Checks {
		for _, r := range c.Tests {
			if c.Name != check || !slices.ContainsFunc(r.Failures, func(f TestFailure) bool { return f.Flaky }) {
				continue
			}
			for _, one := range tests {
				if one.Group == r.Group && one.Name == r.Name {
					known = append(known, one)
				}
			}
		}
	}
	return known
}
