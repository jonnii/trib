package engine

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Whatever keeps trib from an answer about one piece of work, the others still land. That
// is what stopped production on 2026-12-25.
func TestWorkWithoutAnAnswerDoesNotHoldUpTheRest(t *testing.T) {
	for _, drain := range []time.Duration{0, time.Second} {
		t.Run(drain.String(), func(t *testing.T) {
			a, b := twoMachines(t)
			onFakeClock(t, func(t *testing.T) {
				if err := b.run(); err != nil {
					t.Fatal(err)
				}
				b.drain = drain
				a.work("odd", "odd", "")
				odd := a.git("rev-parse", "HEAD")
				var tries atomic.Int32
				inner := b.backend
				b.backend = hookBackend{inner, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
					if on, _ := b.repo.contains(job.Commit, odd); on {
						tries.Add(1)
						return Result{}, errors.New("no such file")
					}
					return inner.Run(ctx, job, out)
				}}
				a.handOver()
				for _, name := range []string{"one", "two", "three"} {
					a.git("switch", "-q", "main")
					a.work(name, name, "")
					a.handOver()
				}
				stop := b.watch()
				eventually(t, "the others land", func() bool {
					files := a.files()
					return strings.Contains(files, "one") && strings.Contains(files, "two") && strings.Contains(files, "three")
				})
				eventually(t, "it is handed back", func() bool { return a.request("odd").State == QueueStateReturned })
				stop()
				if r := a.request("odd"); !strings.Contains(r.Why, "no such file") {
					t.Errorf("returned = %+v", r)
				}
				if n := tries.Load(); n > 12 {
					t.Errorf("it was tried %d times", n)
				}
			}, a, b)
		})
	}
}

// If nothing else is in line, handing it back would only blame the work for what is wrong
// with the machine.
func TestWorkAloneIsTriedUntilThereIsAnAnswer(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		inner, down := b.backend, atomic.Bool{}
		down.Store(true)
		b.backend = hookBackend{inner, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
			if down.Load() {
				return Result{}, errors.New("no worker")
			}
			return inner.Run(ctx, job, out)
		}}
		a.work("good", "fine", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "it is set aside", func() bool { return a.request("good").Tries >= triesAlone })
		if r := a.request("good"); r.State != QueueStateHeld || !strings.Contains(r.Why, "no worker") {
			t.Errorf("held = %+v", r)
		}
		down.Store(false)
		eventually(t, "it lands", func() bool { return strings.Contains(a.files(), "fine") })
		stop()
	}, a, b)
}

func TestWorkWithoutAnAnswerStillCountsAsWaiting(t *testing.T) {
	at := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	f := flowOf([]Event{
		{Kind: WorkHandedOver, Time: at, Branch: "odd", Commit: "abc"},
		{Kind: WorkHeld, Time: at.Add(time.Minute), Branch: "odd", Commit: "abc", State: asideState},
	}, nil)
	f.settle([]Request{{SHA: "abc", Branch: "odd", State: QueueStateHeld, Tries: 3}})
	if quiet := f.quiet(at.Add(20 * time.Minute)); quiet != 20*time.Minute {
		t.Errorf("quiet = %s", quiet)
	}
}

// A child can be waiting even when the only work it builds on is set
// aside. Only the parent has a retry count to use for backoff.
func TestRetryWhenAllRemainingWorkDependsOnTheRequestSetAside(t *testing.T) {
	parent, child := Request{SHA: "parent"}, Request{SHA: "child"}
	l := &lander{Trib: &Trib{out: io.Discard}, every: time.Hour, below: map[string][]Request{child.SHA: {parent}}}
	waiting := []Request{parent, child}
	for _, tc := range []struct {
		last time.Time
		want int
	}{
		{time.Now(), 1}, {time.Now().Add(-2 * time.Hour), 2},
	} {
		l.noteUnanswered(parent.id(), &unanswered{Base: "head", Times: triesAlone, Last: tc.last})
		left, err := l.setAside("head", waiting)
		if err != nil || len(left) != tc.want || left[len(left)-1].SHA != child.SHA || len(l.report.Aside) != 2-tc.want {
			t.Fatalf("left %v, aside %v: %v", left, l.report.Aside, err)
		}
	}
}

func TestRetryDoesNotChooseTheChildBeforeItsParent(t *testing.T) {
	parent, child := Request{SHA: "parent"}, Request{SHA: "child"}
	l := &lander{Trib: &Trib{out: io.Discard}, every: time.Minute, below: map[string][]Request{child.SHA: {parent}}}
	waiting := []Request{parent, child}
	l.batch.suspects = []string{parent.SHA, child.SHA}
	l.noteUnanswered(parent.id(), &unanswered{Base: "head", Times: triesAlone, Last: time.Now()})
	if left, err := l.available("head", waiting); err != nil || len(left) > 0 {
		t.Fatal(left, err)
	}
	l.noteUnanswered(parent.id(), &unanswered{Base: "head", Times: triesAlone, Last: time.Now().Add(-time.Hour)})
	left, err := l.available("head", waiting)
	if err != nil {
		t.Fatal(err)
	}
	if next := l.choose("head", left); len(next) == 0 || next[0].SHA != parent.SHA {
		t.Fatalf("next batch = %v", next)
	}
}
