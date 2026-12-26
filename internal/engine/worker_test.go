package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

func TestWorkerHeartbeat(t *testing.T) {
	t.Setenv("TRIB_VERSION", "deployed")
	a, b := shareFixture(t, newSerialFixture(t))
	onFakeClock(t, func(t *testing.T) {
		if a.queued().Worker != nil {
			t.Fatal("unexpected worker")
		}
		l := lander{Trib: b.Trib, branch: "main"}
		stop := l.reportWorker(context.Background(), true)
		defer stop()
		eventually(t, "idle heartbeat", func() bool {
			w := a.queued().Worker
			return w != nil && w.State == "online" && strings.Contains(w.Summary(), "progressive-stacks, branches-go-on") && strings.Contains(w.Summary(), announcementRefs)
		})
		if w := a.queued().Worker; w == nil || w.Version != "deployed" {
			t.Fatalf("published worker = %+v", w)
		}
		now := time.Now()
		checks := []CheckStatus{{Name: "test", State: "running", Started: &now, TypicalSeconds: 12}}
		l.worker.progress("first", checks)
		checks[0].State = "failed"
		eventually(t, "running checks", func() bool {
			if err := a.repo.fetch(context.Background(), "main"); err != nil {
				return false
			}
			w := a.repo.workerStatus("main", &Verdict{Request: "first"})
			return w != nil && strings.Contains(w.ProgressText(), "test running") && strings.Contains(w.ProgressText(), "typically 12s")
		})
		if w := a.repo.workerStatus("main", &Verdict{Request: "retry"}); len(w.Checks) > 0 {
			t.Fatal("retry inherited previous checks")
		}
	}, a, b)
}

func TestQuietWorker(t *testing.T) {
	a, b := twoMachines(t)
	data, _ := json.Marshal(Worker{Version: "123456789", Updated: time.Now().Add(-quietAfter), Checks: []CheckStatus{{State: "running"}}})
	if err := b.repo.publish(context.Background(), protocol.Workers+"main", string(data), true); err != nil {
		t.Fatal(err)
	}
	w := a.queued().Worker
	if w == nil || w.State != "quiet" || len(w.Checks) > 0 || !strings.Contains(w.Summary(), "12345678") {
		t.Fatalf("worker = %+v", w)
	}
}

func TestTypicalDuration(t *testing.T) {
	runs := []Timing{{Checks: []CheckTime{{"test", "passed", 9}, {"test", "failed", 12}, {"vet", "passed", 13}, {"test", "passed", 1}}}}
	if typicalDuration("test", runs) != 0 {
		t.Fatal("too few samples")
	}
	runs = append(runs, Timing{Checks: []CheckTime{{"test", "passed", 11}, {"test", "passed", 90}}})
	if got := typicalDuration("test", runs); got != 10 {
		t.Fatalf("median = %v", got)
	}
}

func TestQueueReportOwnsCheckingState(t *testing.T) {
	a, b := twoMachines(t)
	a.work("active", "file", "content")
	a.handOver()
	id := a.queued().Requests[0].id()
	now := time.Now()
	started := now.Add(-time.Second)
	verdict := Verdict{Request: id, Time: started}
	worker := Worker{Updated: now, Request: id, Checks: []CheckStatus{{Name: "test", State: CheckStateRunning, Started: &now}}}
	data, err := json.Marshal(worker)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.repo.publish(t.Context(), protocol.Workers+"main", string(data), true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		report QueueReport
		state  QueueState
	}{
		{"active attempt", QueueReport{Checking: &verdict}, QueueStateChecking},
		{"heartbeat only", QueueReport{}, QueueStateWaiting},
		{"hold", QueueReport{Held: []Verdict{verdict}}, QueueStateHeld},
		{"return", QueueReport{Returned: []Verdict{verdict}}, QueueStateReturned},
	} {
		data, err := json.Marshal(tc.report)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.repo.publish(t.Context(), protocol.Queue+"main", string(data), true); err != nil {
			t.Fatal(err)
		}
		got := a.queued()
		if len(got.Requests) != 1 || got.Requests[0].State != tc.state {
			t.Fatalf("%s: requests = %+v, want %s", tc.name, got.Requests, tc.state)
		}
		if got.Worker == nil {
			t.Fatalf("%s: missing worker", tc.name)
		}
		if tc.state == QueueStateChecking {
			if !got.Requests[0].Since.Equal(started) || got.Worker.State != WorkerStateChecking || got.Worker.Request != id || len(got.Worker.Checks) != 1 {
				t.Fatalf("%s: %+v, worker = %+v", tc.name, got.Requests[0], got.Worker)
			}
		} else if got.Worker.State != WorkerStateOnline || got.Worker.Request != "" || len(got.Worker.Checks) != 0 {
			t.Fatalf("%s: worker = %+v", tc.name, got.Worker)
		}
	}
}

func TestWorkerQuietBoundary(t *testing.T) {
	now := time.Unix(100, 0)
	worker := Worker{Updated: now, Request: "active", Checks: []CheckStatus{{State: CheckStateRunning}}, Pool: &PoolStatus{}}
	checking := &Verdict{Request: "active"}
	if got := worker.status(now.Add(quietAfter), checking); got.State != WorkerStateChecking || len(got.Checks) != 1 || got.Pool == nil {
		t.Fatalf("at boundary: %+v", got)
	}
	if got := worker.status(now.Add(quietAfter+time.Nanosecond), checking); got.State != WorkerStateQuiet || len(got.Checks) != 0 || got.Pool != nil {
		t.Fatalf("after boundary: %+v", got)
	}
}

func TestParallelCheckEstimate(t *testing.T) {
	now := time.Now()
	w := Worker{Checks: []CheckStatus{{State: "running", Started: &now, TypicalSeconds: 12}, {State: "running", Started: &now, TypicalSeconds: 20}}}
	if got := w.remaining(now.Add(5 * time.Second)); got != 15*time.Second {
		t.Fatal(got)
	}
	if w.remaining(now.Add(13*time.Second)) != 0 {
		t.Fatal("estimated overdue check")
	}
	for _, state := range []CheckState{CheckStateWaiting, CheckStateFailed, "unknown"} {
		w.Checks[0].State = state
		if w.remaining(now) != 0 {
			t.Errorf("estimated a %s check", state)
		}
	}
}

func TestLandSaysThatLandingIsOff(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		l := lander{Trib: b.Trib, branch: "main"}
		defer l.reportWorker(context.Background(), false)()
		eventually(t, "a report", func() bool { w := a.queued().Worker; return w != nil && w.OnlyChecks })
		a.work("work", "work.txt", "work")
		err := a.Land(context.Background(), "main", LandOptions{Wait: WaitOptions{Timeout: 2 * time.Second, Interval: 50 * time.Millisecond}})
		if !strings.Contains(a.out.String(), "landing is off") {
			t.Errorf("%v\n%s", err, a.out)
		}
	}, a, b)
}

func TestPlanningUsesPublishedStageTimingsAfterRestart(t *testing.T) {
	f := newFixture(t)
	var rep Report
	for _, seconds := range []float64{9, 1, 4} {
		rep.Timings = append(rep.Timings, Timing{By: "run", Checks: []CheckTime{{"good", "passed", seconds}, {"good", "failed", 99}}}, Timing{By: "clean", Checks: []CheckTime{{"good", "passed", 90}}})
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.publish(t.Context(), protocol.Live+"fast", string(data), false); err != nil {
		t.Fatal(err)
	}
	watcher := newTrib(f.repo, f.backend, f.out)
	watcher.live = &reporter{}
	p, err := watcher.look(t.Context(), "main", "main", "fast", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.checks) != 1 || p.checks[0].typical != 4 || p.checks[0].evidence != "" || len(p.timings) != 0 {
		t.Fatalf("plan took more than the estimate from the report: %+v", p)
	}
	if got := watcher.live.runDuration("other", "good"); got != 0 {
		t.Fatalf("another stage inherited %v seconds", got)
	}
}

func TestFirstHeartbeatSharesClaimPublication(t *testing.T) {
	a, b := twoMachines(t)
	newer, older := asWatch(a, 0), asWatch(b, time.Hour)
	name := strings.TrimPrefix(protocol.Workers, protocol.Root) + "main"
	before := gitRuns(a.repo.Dir)
	if err := newer.claimWorker(t.Context(), name, []byte(`{"version":"new"}`)); err != nil {
		t.Fatal(err)
	}
	if got := gitRuns(a.repo.Dir) - before; got > 3 {
		t.Fatalf("used %d Git commands for claim and heartbeat", got)
	}
	if _, ok := newer.log.state[name]; ok || newer.log.heard[name].ID != newer.log.writer.ID {
		t.Fatal("expected only ownership in event history")
	}
	// A stale clone must honor the newer writer when its push retries.
	if err := older.claimWorker(t.Context(), name, []byte(`{"version":"old"}`)); err != nil {
		t.Fatal(err)
	}
	b.wantReport(protocol.Workers+"main", `{"version":"new"}`)
}

func TestUnchangedProgressKeepsHeartbeatDeadline(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		l := lander{Trib: b.Trib, branch: "main"}
		defer l.reportWorker(context.Background(), true)()
		l.worker.progress("request", nil)
		read := func() Worker {
			w, err := b.repo.readWorker("main")
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		eventually(t, "first report", func() bool { return read().Request == "request" })
		first := read().Updated
		before := gitRuns(b.repo.Dir)
		for range 10 {
			l.worker.progress("request", nil)
			time.Sleep(2 * between)
		}
		if got := gitRuns(b.repo.Dir) - before; got != 0 {
			t.Fatalf("duplicate progress ran %d Git commands", got)
		}
		if !read().Updated.Equal(first) {
			t.Fatal("duplicate progress refreshed the heartbeat")
		}
		for time.Since(first) < beat+settle {
			l.worker.progress("request", nil)
			time.Sleep(settle / 2)
		}
		if !read().Updated.After(first) {
			t.Fatal("notifications postponed the heartbeat")
		}
	}, a, b)
}
