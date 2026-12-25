package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
)

func TestEventsAreStepsOfWhatTheyBelongTo(t *testing.T) {
	const land, check = engine.WorkLanded, engine.WorkChecking
	steps := []struct {
		engine.Event
		of string
	}{
		{engine.Event{Kind: engine.WorkPushed, Branch: "a"}, ""},
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "a"}, "landing 2"},
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "b"}, "landing 3"},
		// Both are checked together, under the name of one of them.
		{engine.Event{Kind: check, Branch: "a", Among: 2}, "landing 2"},
		{engine.Event{Kind: check, Branch: "b", Among: 2}, "landing 3"},
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "c"}, "landing 6"},
		{engine.Event{Kind: engine.CheckFailed, Branch: "a", Stage: "fast"}, "landing 2,landing 3"},
		// Then each by itself.
		{engine.Event{Kind: check, Branch: "a", Among: 1}, "landing 2"},
		{engine.Event{Kind: engine.CheckFailed, Branch: "a", Stage: "fast"}, "landing 2"},
		{engine.Event{Kind: engine.WorkReturned, Branch: "a"}, "landing 2"},
		{engine.Event{Kind: check, Branch: "b", Among: 1}, "landing 3"},
		{engine.Event{Kind: engine.CheckPassed, Branch: "b", Stage: "fast"}, "landing 3"},
		// The stage looks at the commit before that is known to be on the branch.
		{engine.Event{Kind: engine.StageChecking, Stage: "fast", Commit: "bb"}, "landing 3"},
		{engine.Event{Kind: engine.CheckSkipped, Stage: "fast", Commit: "bb"}, "landing 3"},
		{engine.Event{Kind: land, Branch: "b", Commit: "bb"}, "landing 3"},
		{engine.Event{Kind: engine.StagePassed, Stage: "fast", Commit: "bb"}, "landing 3"},
		{engine.Event{Kind: engine.StageChecking, Stage: "soak", Commit: "bb"}, "stage soak bb"},
		{engine.Event{Kind: engine.StageFailed, Stage: "soak", Commit: "bb"}, "stage soak bb"},
		{engine.Event{Kind: engine.SearchStarted, Stage: "soak"}, "stage soak bb"},
		// Work that came back is on its way again.
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "a"}, "landing 20"},
		{engine.Event{Kind: engine.PromotionChanged, Stage: "live", Commit: "bb", ID: "p"}, "promotion p"},
		{engine.Event{Kind: engine.StagePassed, Stage: "live", Commit: "aa"}, "stage live aa"},
		{engine.Event{Kind: engine.EnvironmentChanged, Stage: "live", Commit: "bb"}, "promotion p"},
		{engine.Event{Kind: engine.WorkGone, Branch: "x"}, ""},
		{engine.Event{Kind: engine.WorkGone, Branch: "a"}, "landing 20"},
	}
	var events []engine.Event
	for i := range steps {
		steps[i].N = int64(i + 1)
		events = append(events, steps[i].Event)
	}
	for i, of := range grouped(events) {
		if got := strings.Join(of, ","); got != steps[i].of {
			t.Errorf("%d, %s %s: got %q, want %q", i+1, steps[i].Kind, steps[i].Branch, got, steps[i].of)
		}
	}

	// Whoever saw the stage look at the commit hears that it was about landing it.
	var again []int64
	for _, e := range news(events[:15], 14, 10) {
		again = append(again, e.N)
	}
	if !slices.Equal(again, []int64{15, 14, 13}) {
		t.Errorf("got %v", again)
	}
}

// Two pieces of work fail together, so a run has them. Then each is in a run of its own.
func TestStepsOfLandingRuns(t *testing.T) {
	const land, check = engine.WorkLanded, engine.WorkChecking
	steps := []struct {
		engine.Event
		of string
	}{
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "a"}, "run 1"},
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "b"}, "run 1"},
		{engine.Event{Kind: check, Branch: "a", Among: 2, Run: "1"}, "run 1"},
		{engine.Event{Kind: check, Branch: "b", Among: 2, Run: "1"}, "run 1"},
		{engine.Event{Kind: engine.WorkHandedOver, Branch: "c"}, "landing 5"},
		{engine.Event{Kind: engine.CheckFailed, Branch: "a", Stage: "fast", Run: "1"}, "run 1"},
		{engine.Event{Kind: engine.RunEnded, Branch: "a", State: engine.RunSplit, Run: "1"}, "run 1"},
		// The order of events doesn't tell these two apart.
		{engine.Event{Kind: check, Branch: "a", Among: 1, Run: "2", From: "1"}, "run 2"},
		{engine.Event{Kind: check, Branch: "b", Among: 1, Run: "3", From: "1"}, "run 3"},
		{engine.Event{Kind: engine.CheckFailed, Branch: "a", Stage: "fast", Run: "2"}, "run 2"},
		{engine.Event{Kind: engine.CheckPassed, Branch: "b", Stage: "fast", Run: "3"}, "run 3"},
		{engine.Event{Kind: engine.WorkReturned, Branch: "a", Run: "2"}, "run 2"},
		{engine.Event{Kind: engine.StageChecking, Stage: "fast", Commit: "bb"}, "run 3"},
		{engine.Event{Kind: land, Branch: "b", Commit: "bb", Run: "3"}, "run 3"},
		{engine.Event{Kind: engine.StagePassed, Stage: "fast", Commit: "bb"}, "run 3"},
		{engine.Event{Kind: engine.StageChecking, Stage: "soak", Commit: "bb"}, "stage soak bb"},
	}
	var events []engine.Event
	for i := range steps {
		steps[i].N = int64(i + 1)
		events = append(events, steps[i].Event)
	}
	for i, of := range grouped(events) {
		if got := strings.Join(of, ","); got != steps[i].of {
			t.Errorf("%d, %s %s: got %q, want %q", i+1, steps[i].Kind, steps[i].Branch, got, steps[i].of)
		}
	}
	for name, c := range map[string]struct {
		want wanted
		got  []int64
	}{
		"a run, with those that it was split into":      {wanted{run: "1"}, []int64{15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 4, 3, 2, 1}},
		"a run, with the one that it was split from":    {wanted{run: "2"}, []int64{12, 10, 8, 7, 6, 4, 3, 2, 1}},
		"every run that a piece of work was in":         {wanted{work: "b"}, []int64{15, 14, 13, 11, 9, 7, 6, 4, 3, 2, 1}},
		"the run that landed a commit, and what it did": {wanted{commit: "bb"}, []int64{16, 15, 14, 13, 11, 9}},
	} {
		var got []int64
		for _, e := range pageOfEvents(events, 0, c.want).Events {
			got = append(got, e.N)
		}
		if !slices.Equal(got, c.got) {
			t.Errorf("%s: got %v, want %v", name, got, c.got)
		}
	}
	// Whoever saw that work was handed over hears which run it got into.
	var again []int64
	for _, e := range news(events[:3], 2, 10) {
		again = append(again, e.N)
	}
	if !slices.Equal(again, []int64{3, 1}) {
		t.Errorf("got %v", again)
	}
}

func TestBatchChecks(t *testing.T) {
	landing := engine.Request{State: engine.QueueStateChecking, Run: "landing"}
	queue := &engine.Queue{Requests: []engine.Request{landing}}
	if got := batchChecks(queue, nil); got != nil {
		t.Fatalf("landing alone has extra checks %v", got)
	}
	group := engine.Request{State: engine.QueueStateChecking, Run: "parallel", Among: 2}
	ahead := engine.Request{State: engine.QueueStateChecking, Run: "ahead", Among: 1, Ahead: 2}
	queue.Requests = append(queue.Requests, group, ahead, group)
	events := []engine.Event{
		{Kind: engine.CheckPassed, Run: "landing", Check: "test"},
		{Kind: engine.CheckPassed, Run: "old", Check: "test"},
		{Kind: engine.CheckFailed, Run: "parallel", Check: "test"},
		{Kind: engine.CheckStarted, Run: "parallel", Check: "test"},
		{Kind: engine.CheckFailed, Run: "ahead", Check: "test"},
		{Kind: engine.CheckSkipped, Run: "ahead", Check: "vet", Evidence: "abc"},
	}
	got := batchChecks(queue, func() []engine.Event { return events })
	if len(got) != 2 || len(got["parallel"]) != 1 || got["parallel"][0].State != engine.CheckStateRunning ||
		len(got["ahead"]) != 2 || got["ahead"][0].Evidence != "abc" || got["ahead"][1].State != engine.CheckStateFailed {
		t.Fatalf("checks by run = %+v", got)
	}
}
