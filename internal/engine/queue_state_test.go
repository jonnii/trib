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
