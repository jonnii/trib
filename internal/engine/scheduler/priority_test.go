package scheduler

import (
	"testing"
	"time"
)

func TestDurationDoesNotOverridePriority(t *testing.T) {
	short := Priority{TypicalSeconds: 1}
	for _, later := range []Priority{{Aside: true, TypicalSeconds: 20}, {Rank: 1, TypicalSeconds: 20}, {Beside: true, TypicalSeconds: 20}} {
		if !short.Before(later) || later.Before(short) {
			t.Fatal(later)
		}
	}
	if !(Priority{TypicalSeconds: 5}).Before(short) || short.Before(short) {
		t.Fatal("duration tie break")
	}
}

func TestYieldDeadline(t *testing.T) {
	for _, tc := range []struct {
		priority Priority
		level    Level
		first    bool
	}{
		{Priority{}, Foreground, true},
		{Priority{Rank: 2}, Foreground, false},
		{Priority{Rank: 1, Behind: true}, LaterStage, false},
		{Priority{Behind: true, Aside: true}, Background, false},
		{Priority{Aside: true, Speculative: true}, Preview, false},
	} {
		p := tc.priority
		if p.Level() != tc.level || p.First() != tc.first {
			t.Errorf("priority %+v: got %d, first %v", p, p.Level(), p.First())
		}
		if tc.level.Yields(0, time.Second) != (tc.level != Foreground) || tc.level.Yields(time.Second, time.Second) != (tc.level == Preview) {
			t.Errorf("wrong deadline for %d", tc.level)
		}
	}
}
