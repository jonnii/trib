package engine

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestWatchSchedule(t *testing.T) {
	const every = 10 * time.Second
	broken := errors.New("offline")
	failed := fmt.Errorf("test: %w", ErrChecksFailed)
	s := newWatchSchedule(every)
	for _, step := range []struct {
		name         string
		verify, land error
		more, poll   bool
		seconds      int
	}{
		{"startup", nil, nil, false, true, 1},
		{"idle", nil, nil, false, true, 2},
		{"push notifications", nil, nil, false, false, 10},
		{"failed check", failed, nil, false, true, 10},
		{"backlog", failed, nil, true, true, 0},
		{"verification unavailable", broken, nil, true, true, 10},
		{"retry verification", broken, nil, false, true, 20},
		{"both unavailable", broken, broken, true, true, 40},
		{"landing still unavailable", nil, broken, false, true, 20},
		{"landing recovered", nil, nil, false, true, 4},
		{"new work", nil, nil, true, true, 0},
		{"poll after landing", nil, nil, false, true, 1},
		{"fresh landing error", nil, broken, true, true, 10},
	} {
		_, got := s.next(step.verify, step.land, step.more, step.poll)
		if want := time.Duration(step.seconds) * time.Second; got != want {
			t.Fatalf("%s: got %s, want %s", step.name, got, want)
		}
	}
}

func TestWatchRetryLimit(t *testing.T) {
	s := newWatchSchedule(time.Second)
	err := errors.New("offline")
	for range 12 {
		s.next(nil, err, false, false)
	}
	if s.wait != maxRetry || verificationWait(time.Second, maxRetry, err) != maxRetry {
		t.Fatalf("retry delay: %v", s.wait)
	}
}
