package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestWriteTests(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	seen := now.Add(-4 * time.Minute)
	s := engine.TestSummary{Updated: &seen, Known: 774, Runs: 412, Flaky: 7, Wasted: 1385, Checks: make([]engine.CheckTotals, 5),
		Random:  []engine.TestNews{{Name: "TestCheckout", Check: "test", Runs: 412, Failed: 5, Flaky: 4, Wasted: 860, Last: &engine.TestFailure{Time: now.Add(-95 * time.Minute), On: "linux/amd64", Branch: "cart/total"}}},
		Slower:  []engine.TestNews{{Name: "TestSearch", Check: "test", Lately: 9.1, Usually: 3.2}},
		Skipped: []engine.TestNews{{Name: "TestPrinter", Check: "test", Why: "needs a printer"}}}
	const want = `774 tests in 5 checks, last seen 4m0s ago
in 14 days 7 of 412 runs failed on files that also passed, which took 23m5s

fail at random, those that waste the most first
  TestCheckout  test  4 of 412 runs, which took 14m20s, last 1h35m0s ago on linux/amd64 for cart/total; 1 more failed for good

got slower
  TestSearch  test  9.1s lately, 3.2s before

never run
  TestPrinter  test  skipped: needs a printer
`
	var out strings.Builder
	if err := writeTests(&out, s, "main", now); err != nil || out.String() != want {
		t.Errorf("%v, wrote\n%s", err, out.String())
	}
	out.Reset()
	if err := writeTests(&out, engine.TestSummary{}, "main", now); err != nil || !strings.Contains(out.String(), "add tests to a check") {
		t.Errorf("%v, wrote\n%s", err, out.String())
	}
}
