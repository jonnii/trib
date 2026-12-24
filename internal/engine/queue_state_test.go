package engine

import (
	"encoding/json"
	"testing"
	"time"
)

func TestQueueVerdictPrecedence(t *testing.T) {
	now := time.Unix(100, 0)
	report := QueueReport{
		Returned: []Verdict{{Request: "failed", Why: "failure", Log: "output", Checks: []string{"test"}}},
		Held:     []Verdict{{Request: "failed"}, {Request: "held", Why: "wait"}},
		Behind:   []Verdict{{Request: "held"}, {Request: "child", BlockedBy: "parent", Restack: true}, {Request: "refused", Refused: true}},
		Checking: &Verdict{Request: "first", Time: now},
		With:     []RequestID{"second", "failed", "held", "child", "refused"},
	}
	for id, want := range map[string]QueueState{
		"first": QueueStateChecking, "second": QueueStateChecking, "failed": QueueStateReturned,
		"held": QueueStateHeld, "child": QueueStateHeld, "refused": QueueStateReturned, "retry": QueueStateWaiting,
	} {
		q := Request{SHA: "failed", marker: id, State: QueueStateWaiting}
		report.applyVerdict(&q)
		if q.State != want {
			t.Errorf("%s: got %s, want %s", id, q.State, want)
		}
		if want == QueueStateChecking && q.Since != now {
			t.Errorf("batch start: %+v", q)
		}
		if id == "child" && (!q.Restack || q.BlockedBy != "parent") {
			t.Errorf("dependency: %+v", q)
		}
		if id == "held" && q.Why != "wait" {
			t.Errorf("hold: %+v", q)
		}
		if id == "failed" && (q.Log != "output" || q.Why != "failure" || len(q.Checks) != 1) {
			t.Errorf("return: %+v", q)
		}
	}
}

func TestHeartbeatRecoveryAtQuietBoundary(t *testing.T) {
	now := time.Unix(100, 0)
	earlier := now.Add(-time.Second)
	worker := Worker{Request: "current", Updated: now, Checks: []CheckStatus{
		{State: CheckStateRunning, Started: &now}, {State: CheckStateRunning, Started: &earlier},
	}}
	for _, tc := range []struct {
		state QueueState
		age   time.Duration
		want  WorkerState
	}{
		{QueueStateWaiting, quietAfter, WorkerStateChecking},
		{QueueStateWaiting, quietAfter + time.Nanosecond, WorkerStateQuiet},
		{QueueStateHeld, 0, WorkerStateOnline},
		{QueueStateReturned, 0, WorkerStateOnline},
	} {
		requests := []Request{{SHA: "tip", marker: "old", State: QueueStateWaiting}, {SHA: "tip", marker: "current", State: tc.state}}
		w := worker.status(now.Add(tc.age), nil, requests)
		if w.State != tc.want || requests[0].State != QueueStateWaiting {
			t.Fatalf("%+v: %+v, %+v", tc, w, requests)
		}
		if tc.want == WorkerStateChecking {
			if requests[1].State != QueueStateChecking || requests[1].Since != earlier {
				t.Fatalf("recovered: %+v", requests[1])
			}
		} else if requests[1].State != tc.state || len(w.Checks) > 0 {
			t.Fatalf("stale check: %+v, %+v", w, requests)
		}
	}
}

func TestRequestIDsStayStringsOnTheWire(t *testing.T) {
	const previous = `{"gateWait":{"retry":1000},"checking":{"request":"retry"},"with":["other"]}`
	var report QueueReport
	if err := json.Unmarshal([]byte(previous), &report); err != nil {
		t.Fatal(err)
	}
	if report.Checking == nil || report.Checking.Request != "retry" || report.GateWait["retry"] != time.Microsecond || len(report.With) != 1 || report.With[0] != "other" {
		t.Fatalf("decoded %+v", report)
	}
	data, err := json.Marshal(report.With)
	if err != nil || string(data) != `["other"]` {
		t.Fatalf("encoded %s, %v", data, err)
	}
}
