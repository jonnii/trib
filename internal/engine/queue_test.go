package engine

import "testing"

func TestQueueEligibility(t *testing.T) {
	report := QueueReport{
		Returned: []Verdict{{Request: "first"}},
		Held:     []Verdict{{Request: "held"}},
		Behind:   []Verdict{{Request: "child"}, {Request: "refused", Refused: true}},
		Checking: &Verdict{Request: "checking"},
	}
	for _, test := range []struct {
		request Request
		blocked bool
	}{
		{Request{SHA: "tip", marker: "first"}, true},
		{Request{SHA: "tip", marker: "resubmitted"}, false},
		{Request{SHA: "held"}, true},
		{Request{SHA: "child"}, true},
		{Request{SHA: "refused"}, true},
		{Request{SHA: "checking"}, false},
		{Request{SHA: "waiting"}, false},
	} {
		if got := report.blocked(test.request); got != test.blocked {
			t.Errorf("blocked(%s) = %t, want %t", test.request.id(), got, test.blocked)
		}
	}
}
