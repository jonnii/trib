package main

import (
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	if percentile(nil, 95) != 0 {
		t.Fatal("empty sample")
	}
	var waits []time.Duration
	for i := 1; i <= 20; i++ {
		waits = append(waits, time.Duration(i)*time.Second)
	}
	for percent, want := range map[int]int{1: 1, 50: 10, 90: 18, 95: 19, 99: 20, 100: 20} {
		if got := percentile(waits, percent); got != time.Duration(want)*time.Second {
			t.Errorf("p%d = %v, want %ds", percent, got, want)
		}
	}
}
