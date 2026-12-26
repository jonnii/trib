package engine

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

func (f *fixture) pause(opts PauseOptions) {
	f.t.Helper()
	if err := f.Pause(context.Background(), "main", opts); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) resume(opts PauseOptions) {
	f.t.Helper()
	if err := f.Resume(context.Background(), "main", opts); err != nil {
		f.t.Fatal(err)
	}
}

// pausable returns two machines, the second of which has said that it heeds pauses.
func pausable(t *testing.T) (a, b *fixture) {
	t.Helper()
	a, b = twoMachines(t)
	if err := b.repo.publish(t.Context(), protocol.Workers+"main", asJSON(t, Worker{Updated: time.Now(), Capabilities: []string{pausing}}), true); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func (f *fixture) told(kind EventKind) (found []string) {
	f.t.Helper()
	events, err := f.Events("main")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == kind {
			found = append(found, e.String())
		}
	}
	return found
}

func TestNothingLandsWhilePaused(t *testing.T) {
	a, b := pausable(t)
	a.pause(PauseOptions{Landing: true, By: "Ann", Why: "moving the\ndatabase"})
	main := a.remoteMain()
	a.work("one", "one", "")
	a.handOver() // which still works
	b.mustTick()
	b.mustTick()
	if a.remoteMain() != main {
		t.Fatal("something landed")
	}
	const says = "Ann paused landing: moving the database"
	if q := a.queued(); q.Pause.LandingText() != says || q.Pause.New != nil || len(q.Requests) != 1 || q.Requests[0].State != QueueStateWaiting {
		t.Errorf("queue = %+v, pause = %+v", q.Requests, q.Pause)
	}
	a.out.Reset()
	if err := a.Land(context.Background(), "main", LandOptions{Wait: WaitOptions{NoWait: true}}); err != nil || !strings.Contains(a.out.String(), says+". Your work stays queued") {
		t.Errorf("said %q, %v", a.out, err)
	}
	a.out.Reset()
	a.pause(PauseOptions{Landing: true, By: "Bob"})
	if !strings.Contains(a.out.String(), "was paused already, by Ann") || a.queued().Pause.Landing.By != "Ann" {
		t.Errorf("said %q", a.out)
	}

	a.resume(PauseOptions{Landing: true, New: true, By: "Bob"})
	b.mustTick()
	a.wantLanded("one")
	if q := a.queued(); q.Pause != nil {
		t.Errorf("still paused: %+v", q.Pause)
	}
	if got := a.git("ls-remote", "origin", "refs/heads/"+protocol.PauseBranch("main")); got != "" {
		t.Errorf("left %s", got)
	}
	if got := slices.Concat(a.told(QueuePaused), a.told(QueueResumed)); !slices.Equal(got, []string{says, "Bob resumed landing"}) {
		t.Errorf("events = %q", got)
	}
}

// What is being checked goes on, and lands without checking it again.
func TestChecksFinishWhenLandingIsPaused(t *testing.T) {
	a, b := pausable(t)
	main := a.remoteMain()
	a.work("one", "one", "")
	a.handOver()
	ran := 0
	was := b.backend
	b.backend = hookBackend{was, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
		if ran++; ran == 1 {
			a.pause(PauseOptions{Landing: true, By: "Ann"})
		}
		return was.Run(ctx, job, out)
	}}
	b.mustTick()
	b.mustTick()
	if ran != 1 || a.remoteMain() != main {
		t.Fatalf("ran %d checks, and main moved: %t", ran, a.remoteMain() != main)
	}
	if !strings.Contains(b.said(), "has passed and waits, because Ann paused landing") {
		t.Errorf("said %q", b.said())
	}
	a.resume(PauseOptions{Landing: true})
	b.mustTick()
	a.wantLanded("one")
	if ran != 1 {
		t.Errorf("ran %d checks", ran)
	}
}

func TestNoNewWork(t *testing.T) {
	a, b := pausable(t)
	a.work("before", "before", "")
	a.handOver()
	a.pause(PauseOptions{New: true, By: "Ann", Why: "last release"})
	a.work("after", "after", "")
	err := a.Land(context.Background(), "main", LandOptions{Wait: WaitOptions{NoWait: true}})
	if !errors.Is(err, ErrNotTaken) || !strings.Contains(err.Error(), "Ann paused handing over work: last release") {
		t.Fatalf("err = %v", err)
	}
	// An older trib doesn't know that.
	time.Sleep(1100 * time.Millisecond)
	if err := a.publishRequest(context.Background(), "main", marker{name: "after", branch: "after", head: a.git("rev-parse", "HEAD"), title: "late"}); err != nil {
		t.Fatal(err)
	}
	b.mustTick()
	b.mustTick()
	a.wantLanded("before")
	if q := a.request("after"); q.State != QueueStateHeld || !strings.Contains(q.Why, "last release") {
		t.Errorf("after = %+v", q)
	}
	a.resume(PauseOptions{New: true})
	b.mustTick()
	a.wantLanded("before after")
}

func TestPauseThatNobodyCanReadStopsLanding(t *testing.T) {
	a, b := pausable(t)
	main := a.remoteMain()
	a.work("one", "one", "")
	a.handOver()
	a.git("push", "-q", "origin", "HEAD:refs/heads/"+protocol.PauseBranch("main"))
	b.mustTick()
	if a.remoteMain() != main || a.queued().Pause.LandingText() == "" {
		t.Errorf("it went on: %+v", a.queued().Pause)
	}
	a.resume(PauseOptions{Landing: true, New: true})
	b.mustTick()
	a.wantLanded("one")
}

func TestPauseNeedsAWatcherThatHeedsIt(t *testing.T) {
	a, _ := twoMachines(t)
	if err := a.Pause(context.Background(), "main", PauseOptions{Landing: true}); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("err = %v", err)
	}
}

// Nobody has to look into work that waits because a person wants it to.
func TestDialsDontCountAPause(t *testing.T) {
	began := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(m int, e Event) Event { e.Time = began.Add(time.Duration(m) * time.Minute); return e }
	events := []Event{
		at(0, Event{Kind: WorkHandedOver, Branch: "a", Commit: "a"}),
		at(2, Event{Kind: QueuePaused, State: pausedNew}),
		at(5, Event{Kind: QueuePaused, State: pausedLanding}),
		at(10, Event{Kind: WorkHandedOver, Branch: "b", Commit: "b"}),
		at(65, Event{Kind: QueueResumed, State: pausedLanding}),
		at(70, Event{Kind: WorkLanded, Branch: "a", Seconds: 70 * 60}),
	}
	f := flowOf(events[:4], nil)
	f.settle([]Request{{SHA: "a", Branch: "a", State: QueueStateWaiting, Time: began}})
	if d := f.quiet(began.Add(time.Hour)); d != 0 {
		t.Errorf("quiet for %s during the pause", d)
	}
	f = flowOf(events, nil)
	if got := f.landed[0].takes; got != 10*time.Minute {
		t.Errorf("a took %s", got)
	}
	if got := f.waiting(began.Add(75 * time.Minute)); len(got) != 1 || got[0] != 10*time.Minute {
		t.Errorf("b waited %s", got)
	}
}
