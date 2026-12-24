package engine

import (
	"math"
	"testing"
	"time"
)

func TestVerificationRetry(t *testing.T) {
	var r verificationRetry
	now := time.Now()
	for _, d := range []time.Duration{5, 10, 20, 40, 60, 60} {
		r.record("a", now, true)
		if got := r.delay(false, false); got != d*time.Minute {
			t.Fatalf("attempt %d: %s", r.attempts, got)
		}
	}
	if r.delay(true, true) != recheckAfter || r.delay(false, true) != math.MaxInt64 {
		t.Fatal("wrong delay for environment or explained failure")
	}
	r.record("b", now, false)
	if r.attempts != 1 || r.confirmed || r.delay(false, false) != recheckAfter {
		t.Fatal("failure state carried over to a new commit")
	}
}

func TestCleanSchedule(t *testing.T) {
	s := cleanSchedule{interval: time.Hour}
	now := time.Now()
	last := CleanCheck{Commit: "old", Time: now.Add(-time.Hour)}
	ctx, finish, ok := s.start(t.Context(), now, last, "new")
	if !ok || !s.yield(now) || ctx.Err() == nil {
		t.Fatal("expected cancellation")
	}
	if _, _, ok := s.start(t.Context(), now, last, "new"); ok {
		t.Fatal("overlapping clean checks")
	}
	finish()
	_, finish, ok = s.start(t.Context(), now, last, "new")
	if !ok {
		t.Fatal("cancelled check could not restart")
	}
	defer finish()
	if s.yield(now.Add(time.Hour + 1)) {
		t.Fatal("deferred longer than one interval")
	}
}
