package main

import (
	"slices"
	"testing"
)

func TestThreshold(t *testing.T) {
	h := []int{1, 8, 3, 4, 2, 30}
	for mode, want := range map[string]int{"eager": 1, "fixed": 3, "mean": 8, "median": 4} {
		if got := threshold(mode, 3, h); got != want {
			t.Errorf("%s got %d, want %d", mode, got, want)
		}
	}
	if threshold("median", 3, nil) != 3 || threshold("mean", 3, []int{1, 2}) != 3 {
		t.Error("lost the floor")
	}
	// Ignore the first two, without sorting the caller's history.
	recent := append([]int{200, 200}, make([]int, 20)...)
	if threshold("mean", 3, recent) != 3 || h[1] != 8 {
		t.Error("wrong history window or history modified")
	}
}

func TestLimitProtectsAnOldChange(t *testing.T) {
	// Keep a large change waiting while a stream of small changes arrives.
	var items []request
	for i := range 30 {
		items = append(items, request{arrival: i, lines: 1, checks: page})
	}
	items[1].lines = large
	for _, test := range []struct {
		order               string
		limit, passed, wait int
	}{
		{"fifo", 3, 0, 107}, {"small", 3, 28, 1619}, {"bounded-small", 3, 3, 269}, {"bounded-small", 0, 0, 107},
	} {
		var r result
		r.play(slices.Clone(items), options{batch: 1, workers: 1, limit: test.limit}, test.order, "off")
		if len(r.wait) != len(items) || r.passed != test.passed || !slices.Equal(r.large, []int{test.wait}) {
			t.Errorf("%s limit %d got %d landings, %d overtakes, large waits %v", test.order, test.limit, len(r.wait), r.passed, r.large)
		}
	}
}

func TestShareChecks(t *testing.T) {
	items := []request{{checks: engine}, {checks: page}, {checks: page}}
	batch, left := take(items, 2, 3, "bounded-cost")
	if len(left) != 1 || left[0].checks != engine || left[0].passed != 2 || batch[0].checks != page || batch[1].checks != page {
		t.Fatal(batch, left)
	}
	// A younger change chosen first within the same batch never passes the older one.
	var r result
	r.play([]request{
		{checks: page},
		{arrival: 1, lines: large, checks: page},
		{arrival: 2, lines: 1, checks: page},
		{arrival: 3, lines: large, checks: page},
	}, options{batch: 2, workers: 1, limit: 3}, "bounded-small", "off")
	if r.passed != 0 || r.worker != 3*54 {
		t.Fatalf("got %d overtakes and %d worker seconds", r.passed, r.worker)
	}
}

func TestSuccessorUsesOnlySpareSlots(t *testing.T) {
	// One 54-second check per batch. With spare slots, batch 2 can start
	// at 1, but batch 3 must wait for batch 1 to land at 54.
	for _, test := range []struct {
		mode  string
		slots int
		want  []int
	}{
		{"off", 3, []int{54, 107, 160}}, {"eager", 1, []int{54, 107, 160}}, {"eager", 3, []int{54, 54, 106}},
		{"fixed", 3, []int{54, 107, 160}},
	} {
		var r result
		r.play([]request{{checks: page}, {arrival: 1, checks: page}, {arrival: 2, checks: page}}, options{batch: 1, workers: test.slots, floor: 3}, "fifo", test.mode)
		if !slices.Equal(r.wait, test.want) {
			t.Errorf("%s with %d slots got %v", test.mode, test.slots, r.wait)
		}
	}
}

func TestThresholdOnlyAppliesWhileWaiting(t *testing.T) {
	// At 10 two requests can start ahead. At 80 the second request
	// is already running alone and the third must wait until 108.
	for _, test := range []struct {
		at   int
		want []int
	}{
		{10, []int{54, 62, 54}}, {80, []int{54, 106, 82}},
	} {
		var r result
		r.play([]request{{checks: page}, {arrival: 2, checks: page}, {arrival: test.at, checks: page}}, options{batch: 3, workers: 3, floor: 2}, "fifo", "median")
		if !slices.Equal(r.wait, test.want) {
			t.Errorf("arrival %d got %v", test.at, r.wait)
		}
	}
}

func TestBurstWithAndWithoutACap(t *testing.T) {
	o := options{changes: 68, workers: 8}
	for _, tc := range []struct{ cap, batches int }{{8, 9}, {16, 5}, {32, 3}, {64, 2}, {0, 1}} {
		o.batch = tc.cap
		input := stream(o, 1)
		for i := range input {
			input[i].checks = engine | page | common
		}
		var r result
		r.play(input, o, "fifo", "off")
		if len(r.wait) != o.changes || r.finish != 142*tc.batches || r.worker != 751*tc.batches {
			t.Errorf("cap %d got %d landings, finish %d, worker seconds %d", tc.cap, len(r.wait), r.finish, r.worker)
		}
	}
}

func TestOrdersKeepTheBoundAcrossBatches(t *testing.T) {
	o := options{changes: 100, workers: 4, batch: 5, interval: 2, limit: 3, floor: 2}
	for _, order := range []string{"bounded-small", "bounded-base", "bounded-cost"} {
		for _, ahead := range []string{"full", "eager", "median", "mean", "fixed", "off"} {
			var r result
			r.play(stream(o, 12), o, order, ahead)
			if len(r.wait) != o.changes || slices.Min(r.wait) < 0 || r.passed > o.limit {
				t.Errorf("%s %s got %d landings and %d passes", order, ahead, len(r.wait), r.passed)
			}
		}
	}
}

func TestMeasuredCostsKeepTheMasks(t *testing.T) {
	if _, err := measured([]byte(`{"checks":[]}`)); err == nil {
		t.Fatal("accepted missing checks")
	}
	got, err := measured([]byte(`{"checks":[
 {"stage":"fast","check":"page","usual":190.7},
 {"stage":"fast","check":"lint","usual":7},
 {"stage":"fast","check":"test-2","usual":5},
 {"stage":"fast","check":"test-3","usual":4},
 {"stage":"fast","check":"test-4","usual":3},
 {"stage":"fast","check":"test","usual":6},
 {"stage":"fast","check":"test-packages","usual":2},
 {"stage":"fast","check":"vet","usual":8},
 {"stage":"fast","check":"format","usual":0.2},
 {"stage":"soak","check":"test","usual":90}
 ]}`))
	if err != nil || got != [9]int{6, 5, 4, 3, 7, 191, 2, 8, 1} {
		t.Fatal(got, err)
	}
}

func TestMeasuredStaticAnalysisUsesOneSlot(t *testing.T) {
	got, err := measured([]byte(`{"checks":[
 {"stage":"fast","check":"page","usual":19},
 {"stage":"fast","check":"static-analysis","usual":13},
 {"stage":"fast","check":"test-2","usual":5},
 {"stage":"fast","check":"test-3","usual":4},
 {"stage":"fast","check":"test-4","usual":3},
 {"stage":"fast","check":"test","usual":6},
 {"stage":"fast","check":"test-packages","usual":2},
 {"stage":"fast","check":"format","usual":0.2}
 ]}`))
	if err != nil || got != [9]int{6, 5, 4, 3, 13, 19, 2, 0, 1} {
		t.Fatal(got, err)
	}
}
