package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEvidenceSnapshots(t *testing.T) {
	// One landed before branching, another before checking, a third is
	// pending, and a fourth can't be seen until the agent has started.
	history := []*submission{{handed: 1, landed: 2}, {handed: 3, landed: 4}, {handed: 5, landed: 15}, {handed: 8, landed: 15}}
	var q submission
	q.Base, q.Ready = 2, 8
	for _, tc := range []struct {
		policy     strategy
		stop, want int
	}{
		{strategy{}, 0, 1},
		{strategy{latest: true}, 0, 2},
		{strategy{latest: true, predict: true}, 0, 3},
		{strategy{latest: true, predict: true}, 1, 1},
		{strategy{latest: true, predict: true}, 2, 3},
	} {
		if base, got := tc.policy.snapshot(history, &q, tc.stop); base != 1 || got != tc.want {
			t.Errorf("%+v got %d/%d", tc, base, got)
		}
	}
}

func TestEvidenceStaleAndPending(t *testing.T) {
	// The first request has no evidence and occupies the watcher for 71s.
	// All four common checks take one second apiece on the agent.
	agent := [len(seconds)]int{1, 1, 1, 1, 1, 1, 1, 1, 1}
	for _, tc := range []struct {
		ready             int
		p                 strategy
		stop, land, tries int
	}{
		{80, strategy{}, 0, 2, 0},
		{80, strategy{latest: true}, 0, 1, 4},
		{10, strategy{latest: true}, 0, 2, 0},
		{10, strategy{latest: true, predict: true}, 0, 1, 4},
		{10, strategy{latest: true, predict: true}, 1, 2, 0},
	} {
		edits := []edit{{Area: "other"}, {Ready: tc.ready, Area: "other", Evidence: true}}
		var r evidenceResult
		r.play(edits, options{workers: 8}, tc.p, agent, evidenceOptions{keepTip: true, stopAt: tc.stop})
		if r.landing != tc.land*cost(common) || r.agent != 4+tc.tries || r.predictions != tc.tries || r.misses != 0 || r.clear != 2-tc.land {
			t.Errorf("%+v got %+v", tc, r)
		}
		if r.total[1] != r.wait[1]+1 {
			t.Fatal(r)
		}
	}
}

func TestEvidenceCannotSeeConcurrentEdits(t *testing.T) {
	// Both agents know about the active batch. Neither knows about the
	// other. The two proofs miss for different reasons: a later edit, and
	// an earlier edit absent from the snapshot. Run each check just once.
	edits := []edit{{Area: "other"}, {Area: "other", Ready: 10, Evidence: true}, {Area: "other", Ready: 10, Evidence: true}}
	var r evidenceResult
	r.play(edits, options{workers: 8}, strategy{latest: true, predict: true}, [len(seconds)]int{4: 1, 6: 1, 7: 1, 8: 1}, evidenceOptions{})
	if r.batches != 2 || r.clear != 0 || r.landing != 2*cost(common) || r.predictions != 8 || r.misses != 8 || r.wasted != 8 || r.agent != 8 {
		t.Fatal(r)
	}
}

func TestEvidenceOnlyInvalidatesSharedInputs(t *testing.T) {
	edits := []edit{{Area: "engine", Evidence: true, Part: 1}, {Area: "engine", Evidence: true, Part: 2}}
	agent := [len(seconds)]int{1, 1, 1, 1, 1, 1, 1, 1, 1}
	for _, tc := range []struct {
		narrow     bool
		land, work int
	}{{false, common | engine, 16}, {true, common, 10}} {
		var r evidenceResult
		r.play(edits, options{workers: 8}, strategy{narrow: tc.narrow}, agent, evidenceOptions{})
		if r.batches != 1 || r.landing != cost(tc.land) || r.agent != tc.work {
			t.Fatal(r)
		}
	}
	// Shared inputs invalidate all four pieces even under the narrow policy.
	edits[1].Part = 0
	if edits[1].mask(true) != common|engine {
		t.Fatal(edits)
	}
}

func TestEvidenceMatchesQueueWithoutProofs(t *testing.T) {
	o := options{changes: 100, interval: 25, workers: 3, batch: 5}
	var baseline result
	baseline.play(stream(o, 1), o, "fifo", "off")
	edits := editsFor(o, 1, 0, 50)
	var r evidenceResult
	r.play(edits, o, strategy{latest: true, predict: true}, seconds, evidenceOptions{})
	if !slices.Equal(baseline.wait, r.wait) || r.agent != 0 || r.landing != baseline.worker || r.affected != r.landing {
		t.Fatal(r)
	}
	for i, e := range editsFor(o, 1, 100, 50) {
		edits[i].Evidence = true
		if edits[i] != e {
			t.Fatal("coverage changed the workload")
		}
	}
}

func TestEvidenceTimingAndTrace(t *testing.T) {
	data := []byte(`{"checks":[
 {"stage":"fast","check":"page","usual":19,"commit":2},
 {"stage":"fast","check":"static-analysis","usual":13,"commit":4.5},
 {"stage":"fast","check":"test-2","usual":5},
 {"stage":"fast","check":"test-3","usual":4},
 {"stage":"fast","check":"test-4","usual":3},
 {"stage":"fast","check":"test","usual":6},
 {"stage":"fast","check":"test-packages","usual":2},
 {"stage":"fast","check":"format","usual":0.2}
 ]}`)
	agent, err := measuredCosts(data, true)
	if err != nil || agent != [9]int{6, 5, 4, 3, 5, 2, 2, 0, 1} {
		t.Fatal(agent, err)
	}
	file := filepath.Join(t.TempDir(), "trace.json")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"bad", "[]", `[{"area":"engine","base":1}]`, `[{"area":"page","part":1}]`, `[{"area":"unknown"}]`} {
		write(s)
		if _, err := readTrace(file); err == nil {
			t.Error(s)
		}
	}
	write(`[{"area":"engine","ready":5,"base":0,"part":1,"evidence":true}]`)
	var out strings.Builder
	if err := (evidenceOptions{trace: file}).compare(&out, options{workers: 8}, 30, agent); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Edits compared  1") || strings.Count(out.String(), "100.0%") != 5 {
		t.Fatal(out.String())
	}
}
