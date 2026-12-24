package server

import (
	"slices"
	"testing"

	"github.com/jonnii/trib/internal/engine"
)

func TestPageOfEventsHasWhatIsWanted(t *testing.T) {
	events := []engine.Event{
		{N: 1, Kind: engine.WorkPushed, Branch: "fix", Commit: "aaa", Title: "Fix it", By: "Ann"},
		{N: 2, Kind: engine.WorkLanded, Branch: "fix", Commit: "bbb", Title: "Fix it", By: "Ann"},
		{N: 3, Kind: engine.StagePassed, Stage: "fast", Commit: "bbb"},
		{N: 4, Kind: engine.CommitsQuarantined, Commit: "ccc", Commits: []string{"bbb"}},
		{N: 5, Kind: engine.StagePassed, Stage: "fast", Commit: "ccc"},
	}
	for name, c := range map[string]struct {
		want   wanted
		before int64
		got    []int64
	}{
		"everything":       {got: []int64{5, 4, 3, 2, 1}},
		"older":            {before: 3, got: []int64{2, 1}},
		"work":             {want: wanted{work: "fix"}, got: []int64{3, 2, 1}},
		"stage":            {want: wanted{stage: "fast"}, got: []int64{5, 3}},
		"commit":           {want: wanted{commit: "bbb"}, got: []int64{4, 3, 2}},
		"words":            {want: wanted{words: []string{"fix", "ann"}}, got: []int64{2, 1}},
		"words and commit": {want: wanted{words: []string{"fix"}, commit: "bbb"}, got: []int64{2}},
	} {
		got := []int64{}
		for _, e := range pageOfEvents(events, c.before, c.want).Events {
			got = append(got, e.N)
		}
		if !slices.Equal(got, c.got) {
			t.Errorf("%s: got %v, want %v", name, got, c.got)
		}
	}
}
