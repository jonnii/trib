package engine

import "testing"

func TestReportAfterLanding(t *testing.T) {
	active := &Verdict{Request: "first"}
	for _, tc := range []struct {
		name     string
		checking *Verdict
		work     []Request
		preserve bool
	}{
		{"whole batch", active, []Request{{marker: "second"}, {marker: "first"}}, false},
		{"overtaking", active, []Request{{marker: "other"}}, true},
		{"new request for same tip", active, []Request{{SHA: "first", marker: "retry"}}, true},
		{"watcher-generated request", active, []Request{{SHA: "first"}}, false},
		{"no active batch", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := QueueReport{Checking: tc.checking, With: []RequestID{"second"}, Error: "previous error"}
			got := original.afterLanding(tc.work)
			if got.Error != "" {
				t.Fatal(got.Error)
			}
			if tc.preserve {
				if got.Checking != active || len(got.With) != 1 || got.With[0] != "second" {
					t.Fatalf("lost batch: %+v", got)
				}
			} else if got.Checking != nil || got.With != nil {
				t.Fatalf("stale batch: %+v", got)
			}
			if original.Checking != tc.checking || len(original.With) != 1 || original.Error == "" {
				t.Fatal("changed the live report before publishing")
			}
		})
	}
}
