package engine

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestWorkerMeasurements(t *testing.T) {
	for stat, want := range map[string]time.Duration{"": -1, "throttled_usec invalid": -1, "nr_throttled 10\nthrottled_usec 1234\n": 1234 * time.Microsecond} {
		if got := throttleTime(stat); got != want {
			t.Fatalf("%q gave %s, want %s", stat, got, want)
		}
	}
	f := newFixture(t)
	w := &workshop{Trib: f.Trib}
	first := w.measure(&SentJob{})
	second := w.measure(&SentJob{})
	second()
	first()
	w.measure(&SentJob{})()
	if got := f.said(); strings.Count(got, "peak jobs 2") != 2 || strings.Count(got, "peak jobs 1") != 1 {
		t.Fatal(got)
	}
}

// A machine can run checks through a command that gives them its tools. The evidence is the
// same as without.
func TestChecksRunThroughACommand(t *testing.T) {
	f := newFixture(t)
	local := f.backend.(*Local)
	local.with = []string{"env", "TOOLS=here"}
	var out bytes.Buffer
	res, err := local.Run(t.Context(), Job{Check: "tools", Commit: f.git("rev-parse", "HEAD"), Command: `test "$TOOLS" = here`}, &out)
	if err != nil || !res.Passed {
		t.Fatalf("%+v, %v: %s", res, err, &out)
	}
}
