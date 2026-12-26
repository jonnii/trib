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

func TestReconcileQueue(t *testing.T) {
	report := QueueReport{
		Returned: []Verdict{{Request: "old"}, {Request: "failed"}},
		Held:     []Verdict{{Request: "held"}, {Request: "gone"}},
		Behind:   []Verdict{{Request: "child"}},
	}
	requests := []Request{
		{SHA: "tip", marker: "new"},
		{SHA: "failed"},
		{SHA: "held"},
		{SHA: "child"},
		{SHA: "last"},
	}
	current, waiting := report.reconcile(requests)
	if len(current) != 5 || current["new"].SHA != "tip" || current["held"].SHA != "held" || current["failed"].SHA != "failed" || current["child"].SHA != "child" {
		t.Fatalf("current: %+v", current)
	}
	if len(waiting) != 2 || waiting[0].id() != "new" || waiting[1].id() != "last" {
		t.Fatalf("waiting: %+v", waiting)
	}
	if len(report.Returned) != 1 || report.Returned[0].Request != "failed" || len(report.Held) != 1 || report.Held[0].Request != "held" {
		t.Fatalf("stale verdicts: %+v", report)
	}
}

func TestQueueEstimatesUseTheWatcherCeiling(t *testing.T) {
	for _, test := range []struct{ limit, waiting, want int }{
		{0, 90, DefaultBatch}, {12, 90, 12}, {12, 1, 12}, {-1, 120, 120}, {-1, 0, 1},
	} {
		r := QueueReport{Batch: test.limit}
		if got := r.batchSize(test.waiting); got != test.want {
			t.Errorf("%+v got %d", test, got)
		}
	}
}
