package engine

import (
	"math"
	"slices"
	"testing"
	"time"
)

// checked has a run whose checks took these minutes, one after the other in each place.
func (d *day) checked(m float64, state string, work []string, places ...[]checkJob) {
	d.runs++
	run := "run" + string(rune('a'+d.runs))
	for _, name := range work {
		d.add(m, Event{Kind: WorkChecking, Run: run, Branch: name, Commit: name + "-sha"})
	}
	last := m
	for _, place := range places {
		at := m
		for _, j := range place {
			at += j.take.Minutes()
			d.add(at, Event{Kind: CheckPassed, Run: run, Stage: "fast", Check: j.check, Seconds: j.take.Seconds()})
		}
		last = max(last, at)
	}
	if state != runLanded {
		d.add(last, Event{Kind: RunEnded, Run: run, State: state})
		return
	}
	for _, name := range work {
		handed := m
		for _, e := range d.events {
			if e.Kind == WorkHandedOver && e.Branch == name {
				handed = e.Time.Sub(midnight).Minutes()
			}
		}
		d.add(last, Event{Kind: WorkLanded, Run: run, Branch: name, Commit: "landing-" + name, Seconds: (last - handed) * 60})
	}
}

func job(check string, minutes float64) checkJob {
	return checkJob{check: check, take: time.Duration(minutes * float64(time.Minute))}
}

var fastStage = []Stage{{Name: "fast", Checks: []string{"test", "lint", "vet"}}, {Name: "soak", Checks: []string{"soak"}}}

func (d *day) bottlenecks(t *testing.T, elsewhere []Timing, o BottleneckOptions) *Bottlenecks {
	t.Helper()
	sorted := slices.SortedStableFunc(slices.Values(d.events), func(a, b Event) int { return a.Time.Compare(b.Time) })
	b, err := bottlenecksOf(sorted, fastStage, elsewhere, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func near(a, b float64) bool { return math.Abs(a-b) < .01 }

func TestBottlenecksRankWhatHoldsARunUp(t *testing.T) {
	d := &day{}
	// vet takes longer than lint, but only lint is in the way of the longest check.
	d.checked(0, runLanded, []string{"a"}, []checkJob{job("lint", 1), job("test", 4)}, []checkJob{job("vet", 2)})
	b := d.bottlenecks(t, []Timing{{By: "clean", Time: minute(3), Checks: []CheckTime{{"test", CheckStatePassed, 60}}}},
		BottleneckOptions{If: []WhatIf{{Check: "t*", Takes: time.Minute}, {Check: "vet", Part: 2}}})
	if c := b.Checking; c == nil || c.Runs != 1 || !near(c.Mean, 300) || !near(c.Longest, 240) {
		t.Fatalf("%+v", c)
	}
	want := []Shorter{{ShorterAlone, "", 180}, {ShorterCheck, "test", 120}, {ShorterPlace, "", 60}, {ShorterCheck, "lint", 30}}
	if len(b.Shorter) != len(want) {
		t.Fatalf("%+v", b.Shorter)
	}
	for i, s := range b.Shorter {
		if s.Kind != want[i].Kind || s.Check != want[i].Check || !near(s.Seconds, want[i].Seconds) {
			t.Errorf("%+v, want %+v", s, want[i])
		}
	}
	if b.Asked == nil || !near(b.Asked.Mean, 240) { // vet is the longest then
		t.Errorf("%+v", b.Asked)
	}
	if _, err := bottlenecksOf(d.events, fastStage, nil, nil, BottleneckOptions{If: []WhatIf{{Check: "tset", Part: .5}}}); err == nil {
		t.Error("a check that doesn't exist went through")
	}
}

func TestReplayKeepsWhatARunWaitedFor(t *testing.T) {
	begins := func(check string, at, take float64) checkJob {
		j := job(check, take)
		j.begin = time.Duration(at * float64(time.Minute))
		return j
	}
	// The second place opened after 3 minutes, and nothing ran in the first one for 2.
	r := newReplay([]checkJob{begins("a", 1, 1), begins("b", 4, 5), begins("c", 4, 1)})
	if end, _ := r.play(sameTime); end != 9*time.Minute || len(r.opens) != 2 {
		t.Errorf("%v in %v", end, r.opens)
	}
	half := func(j checkJob) time.Duration { return j.take / 2 }
	if end, longest := r.play(half); end != 6*time.Minute+30*time.Second || longest != 150*time.Second {
		t.Errorf("%v, %v", end, longest)
	}
}

func TestBottlenecksSplitTheWait(t *testing.T) {
	d := &day{}
	d.checked(0, runLanded, []string{"other"}, []checkJob{job("test", 1)})
	d.hand(1, "a")
	d.add(2, Event{Kind: WorkHeld, Branch: "a", Commit: "a-sha"})
	d.add(4, Event{Kind: WorkReleased, Branch: "a", Commit: "a-sha"})
	d.checked(5, RunFailed, []string{"a"}, []checkJob{job("test", 3)})
	d.checked(8, RunInterrupted, []string{"a"}, []checkJob{job("test", 1)})
	d.checked(10, RunPassed, []string{"a"}, []checkJob{job("test", 4)}) // and lands with no more checks
	d.add(14, Event{Kind: CheckSkipped, Run: "lands", Check: "test", Stage: "fast"})
	d.add(14, Event{Kind: WorkChecking, Run: "lands", Branch: "a", Commit: "a-sha"})
	d.add(14.5, Event{Kind: WorkLanded, Run: "lands", Branch: "a", Seconds: 13.5 * 60})
	// Its handover is before the first of these runs, so nobody knows what it waited for.
	if b := d.bottlenecks(t, nil, BottleneckOptions{From: minute(1.5)}); b.Landing != nil {
		t.Errorf("%+v", b.Landing)
	}
	b := d.bottlenecks(t, nil, BottleneckOptions{})
	if l := b.Landing; l == nil || l.Changes != 2 || !near(l.Mean*2, 14.5*60) || !near(l.Held*2, 120) || !near(l.Failed*2, 180) || !near(l.Stopped*2, 60) || !near(l.Checks*2, 330) || !near(l.Line*2, 180) {
		t.Errorf("%+v", l)
	}
	if b.Reused != 0 || b.Checks[0].Reused != 0 || b.Checking.Runs != 2 || b.Ended[RunFailed] != 1 {
		t.Errorf("%+v", b)
	}
}

func TestBottlenecksShowWorkThatPassedAndDidNotLand(t *testing.T) {
	d := &day{}
	d.hand(0, "a")
	d.checked(0, "", []string{"a"}, []checkJob{job("test", 3)}) // passes beside another landing,
	for i := range d.events {
		if d.events[i].Kind == RunEnded { // which goes on for two more minutes
			d.events[i].Time, d.events[i].State = minute(5), RunPassed
		}
	}
	d.checked(6, runLanded, []string{"a"}, []checkJob{job("test", 4)})
	b := d.bottlenecks(t, nil, BottleneckOptions{})
	if l := b.Landing; l == nil || !near(l.Mean, 600) || !near(l.Checks, 180) || !near(l.Idle, 120) || !near(l.Line, 60) || !near(l.Again, 240) {
		t.Errorf("%+v", l)
	}
}

func TestBottlenecksLookAtTheNewestRuns(t *testing.T) {
	d := &day{}
	d.add(0, Event{Kind: CheckPassed, Run: "half gone", Check: "test", Stage: "fast", Seconds: 6000})
	d.add(1, Event{Kind: WorkLanded, Run: "half gone", Branch: "old"})
	for i := range 40 {
		took := 1.0
		if i >= 30 {
			took = 2
		}
		d.checked(float64(10+i*5), runLanded, []string{"work"}, []checkJob{job("test", took)})
	}
	d.add(300, Event{Kind: WorkChecking, Run: "goes on", Branch: "new"})
	b := d.bottlenecks(t, nil, BottleneckOptions{Runs: 20})
	c := b.Checks[0]
	if b.Runs != 20 || !b.More || !b.From.Equal(minute(110)) || c.Check != "test" || c.Ran != 20 || c.Before != 60 || c.Since != 120 {
		t.Errorf("%+v", b)
	}
	if b = d.bottlenecks(t, nil, BottleneckOptions{Runs: 100}); b.Runs != 40 || b.More {
		t.Errorf("%d runs, more %v", b.Runs, b.More)
	}
	if b = d.bottlenecks(t, nil, BottleneckOptions{From: minute(1000)}); b.Runs != 0 || b.Shorter == nil || b.Checks == nil {
		t.Errorf("%+v", b)
	}
}

func TestBottlenecksOfARealBranch(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "work")
	a.handOver()
	b.watch()
	eventually(t, "the run is over", func() bool {
		found, err := a.Bottlenecks(t.Context(), "main", BottleneckOptions{Runs: 10})
		if err != nil {
			t.Fatal(err)
		}
		return found.Runs == 1 && found.Ended[runLanded] == 1 && found.Checking != nil
	})
}

func TestAssemblyCountsLandedChangesAndOnlyObservedPredictions(t *testing.T) {
	predicted := func(id string) map[string][]edit {
		var groups []any
		if id != "" {
			groups = []any{map[string]any{"run": map[string]any{"id": id}, "ahead": float64(2)}}
		}
		return map[string][]edit{"queue/main": {{To: map[string]any{"groups": groups}}}}
	}
	d := new(day)
	d.add(1, Event{Kind: Noted, Changes: predicted("yes")})
	d.add(1, Event{Kind: WorkChecking, Run: "yes", Branch: "a"})
	d.add(2, Event{Kind: Noted, Changes: predicted("")})
	d.add(3, Event{Kind: CheckPassed, Check: "vet", Run: "yes", Seconds: 120})
	d.add(3, Event{Kind: RunEnded, Run: "yes", State: RunPassed})
	for i, name := range []string{"a", "b", "c"} {
		d.add(4, Event{Kind: WorkLanded, Run: "one", Branch: name, Seconds: float64(i+1) * 60})
	}
	d.add(5, Event{Kind: Noted, Changes: predicted("no")})
	d.add(5, Event{Kind: WorkChecking, Run: "no", Branch: "x"})
	d.add(6, Event{Kind: CheckPassed, Check: "vet", Run: "no", Seconds: 30})
	d.add(6, Event{Kind: RunEnded, Run: "no", State: RunPostponed})
	d.add(6, Event{Kind: Noted, Changes: predicted("")})
	d.add(7, Event{Kind: RunEnded, Run: "unrelated", State: RunPostponed})
	got := d.bottlenecks(t, nil, BottleneckOptions{}).Assembly
	want := Assembly{Batches: 1, Changes: 3, MeanSize: 3, MedianSize: 3, Largest: 3, P50: 120, P95: 180, Max: 180, WorkerPerChange: 50, Ahead: 2, Hits: 1, Discarded: 1, DiscardedSeconds: 30, Overlap: 60}
	if got == nil || *got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
