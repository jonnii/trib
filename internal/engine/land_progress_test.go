package engine

import (
	"strings"
	"testing"
	"time"
)

func TestLandingProgress(t *testing.T) {
	var out strings.Builder
	p := newLandProgress(&out)
	start := time.Unix(1000, 0)
	q := Queue{
		Requests: []Request{
			{Branch: "other", SHA: "tip", marker: "attempt", State: QueueStateChecking},
			{Branch: "mine", State: QueueStateWaiting, Time: start},
		},
		Worker: &Worker{Request: "attempt", Checks: []CheckStatus{
			{Name: "vet", Evidence: "base", State: CheckStatePassed},
			{Name: "test", State: CheckStateRunning, Started: &start, TypicalSeconds: 120},
		}},
	}
	mine := &q.Requests[1]
	for i := 0; i <= 60; i += 3 {
		p.report(&q, mine, "main", 1, start.Add(time.Duration(i)*time.Second))
	}
	// The same heartbeat now describes our checks too, as part of the batch.
	mine.State, mine.Since = QueueStateChecking, start
	p.report(&q, mine, "main", 1, start.Add(61*time.Second))
	p.report(&q, mine, "main", 1, start.Add(64*time.Second))
	q.Worker.Checks[1].State = CheckStateFailed
	p.report(&q, mine, "main", 1, start.Add(65*time.Second))
	want := `mine queued, 1 ahead, checking other (1/2 passed), queued for 0s
mine queued, 1 ahead, checking other (1/2 passed), queued for 1m0s
checking mine merged with main, vet proven, test running, checking for 1m1s, about 59s left
checking mine merged with main, vet proven, test failed, checking for 1m5s
`
	if out.String() != want {
		t.Fatalf("got:\n%swant:\n%s", out.String(), want)
	}
	q.Worker.Request = "tip"
	if got := q.otherChecks(); got != "" {
		t.Fatalf("stale attempt: %s", got)
	}
	q.Worker.State = WorkerStateQuiet
	if got := q.otherChecks(); got != ", worker reports stopped" {
		t.Fatal(got)
	}
}

func TestLandingTerminalClock(t *testing.T) {
	var out strings.Builder
	p := newLandProgress(&out)
	p.terminal = true
	now := time.Now()
	p.display("checking mine", "1s", now)
	p.display("checking mine", "4s", now.Add(3*time.Second))
	p.say("connection lost")
	p.clear()
	if got := out.String(); got != "checking mine\n\r\033[K1s\r\033[K4s\r\033[Kconnection lost\n" {
		t.Fatalf("%q", got)
	}
}
