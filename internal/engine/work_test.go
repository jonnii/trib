package engine

import (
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
