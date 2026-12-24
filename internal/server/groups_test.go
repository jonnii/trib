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
