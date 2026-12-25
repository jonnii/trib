package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestBottlenecks(t *testing.T) {
	at := time.Date(2026, 12, 25, 9, 30, 0, 0, time.Local)
	b := &engine.Bottlenecks{From: at, To: at.Add(time.Hour), Runs: 3, More: true, Ended: map[string]int{"landed": 2, engine.RunFailed: 1}, Reused: 1,
		Landing:  &engine.LandingShare{Changes: 1, Mean: 100, Usual: 100, Slow: 100, Checks: 25, Line: 75},
		Checking: &engine.CheckingRuns{Runs: 1, Mean: 200, Longest: 150},
		Asked:    &engine.CheckingRuns{Runs: 1, Mean: 100, Longest: 75},
		Shorter:  []engine.Shorter{{Kind: engine.ShorterCheck, Check: "test", Seconds: 50}},
		Checks:   []engine.CheckCost{{Stage: "fast", Check: "test", Ran: 2, Failed: 1, Total: 300, Usual: 150, Slow: 150, Before: 100, Since: 150}, {Check: "never"}}}
	var out strings.Builder
	if err := writeBottlenecks(&out, b, "main"); err != nil {
		t.Fatal(err)
	}
	const want = `main, 3 landing runs from 2026-12-25 09:30 to 2026-12-25 10:30; -n looks at more

1 change took 1m40s to land on average, usually 1m40s, and one in ten over 1m40s
  in line behind other work  1m15s  75%
  its own checks             25s    25%

1 run passed their checks in 3m20s on average, of which the longest check took 2m30s
  the others: 1 failed, 1 landed work without running a check
  with what you asked about, they would take 1m40s, 1m40s (50%) shorter

what would make those runs shorter, each by itself, and by how much at least
  test in half the time  50s  25%

checks ran for 5m0s in all, for landing work and after that
  stage  check  total  share  ran  failed  flaky  reused  usual  1 in 10 over  at commit  clean
  fast   test   5m0s   100%   2    1       0      0       2m30s  2m30s         -          -

checks whose usual time changed between the older and the newer half of their runs
  check  before  since
  test   1m40s   2m30s
`
	if out.String() != want {
		t.Errorf("%s", out.String())
	}
}

func TestParseWhatIf(t *testing.T) {
	for s, want := range map[string]engine.WhatIf{
		"test=30s":  {Check: "test", Takes: 30 * time.Second},
		"test*=50%": {Check: "test*", Part: .5},
	} {
		if got, err := parseWhatIf(s); err != nil || got != want {
			t.Errorf("%s: %+v, %v", s, got, err)
		}
	}
	for _, s := range []string{"test", "=30s", "=50%", "test=", "test=0s", "test=-5%", "test=fast"} {
		if got, err := parseWhatIf(s); err == nil {
			t.Errorf("%s: %+v", s, got)
		}
	}
}
