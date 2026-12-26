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

func TestACheckCanSayThatItCouldNotTell(t *testing.T) {
	f := newFixture(t)
	f.checking("echo starting; echo; echo no database; exit 75")
	f.git("commit", "-q", "-m", "the check")
	var out strings.Builder
	for _, keep := range []bool{false, true} {
		out.Reset()
		job := Job{Check: "good", Command: "echo starting; echo; echo no database; exit 75", Commit: f.git("rev-parse", "HEAD"), Keep: keep}
		_, err := f.backend.Run(t.Context(), job, &out)
		u := untold(err)
		if u == nil || u.Error() != "good couldn't tell (exit status 75): starting / no database" || !strings.Contains(out.String(), "no database") {
			t.Errorf("keep %t: err = %v, printed %q", keep, err, out.String())
		}
	}
}

func TestUntoldOnlyIfNothingElseWentWrong(t *testing.T) {
	a, b := &Untold{Checks: []string{"b"}, Said: "down"}, &Untold{Checks: []string{"a"}, Said: "down"}
	if u := untold(a, b); u == nil || u.Error() != "a, b couldn't tell (exit status 75): down" {
		t.Errorf("both = %v", u)
	}
	if untold() != nil || untold(nil) != nil || untold(a, errors.New("disk full")) != nil {
		t.Error("something else went wrong, or nothing did")
	}
}

func TestCommitAsksAgainIfACheckCouldNotTell(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; test $(wc -l <LOG) -gt 2 || { echo no database; exit 75; }")
	onFakeClock(t, func(t *testing.T) {
		if err := f.Commit(t.Context(), CommitOptions{}, []string{"-m", "fine"}); err != nil {
			t.Fatalf("%v\n%s", err, f.out)
		}
		if message := f.git("log", "-1", "--format=%B"); f.runs() != 3 || strings.Contains(message, "failed=") || !strings.Contains(f.out.String(), "no database") {
			t.Errorf("%d runs, committed\n%s\nsaid\n%s", f.runs(), message, f.out)
		}
	}, f)
}

func TestCommitDoesNotBlameTheChangeIfACheckCouldNotTell(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; echo no database; exit 75")
	onFakeClock(t, func(t *testing.T) {
		head := f.git("rev-parse", "HEAD")
		err := f.Commit(t.Context(), CommitOptions{}, []string{"-m", "fine"})
		if err == nil || errors.Is(err, ErrChecksFailed) || !strings.Contains(err.Error(), "nothing says that your change is wrong") || f.git("rev-parse", "HEAD") != head {
			t.Errorf("err = %v", err)
		}
		if f.runs() != 3 || strings.Contains(f.out.String(), "FAIL") {
			t.Errorf("%d runs, said\n%s", f.runs(), f.out)
		}
	}, f)
}

// What failed is what somebody has to mend, whether or not another check could tell.
func TestAFailureCountsBesideACheckThatCouldNotTell(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	checks := []plannedCheck{
		{name: "bad", key: "1", Run: "exit 1"},
		{name: "open", key: "2", Run: "echo no database; exit 75"},
	}
	_, err := f.runChecks(t.Context(), head, checks, nil)
	failed, ok := errors.AsType[*failure](err)
	if !ok || strings.Join(names(failed.checks), " ") != "bad" || !strings.Contains(unfinished(failed), "open couldn't tell") {
		t.Fatalf("err = %v, %+v", err, failed)
	}
	_, err = f.runChecks(t.Context(), head, checks[1:], nil)
	if untold(err) == nil {
		t.Errorf("err = %v", err)
	}
}

// brokenFor has a check say that it couldn't tell, for commits that hold on to something.
func (f *fixture) brokenFor(broken func(commit string) bool) (tries *atomic.Int32) {
	tries = new(atomic.Int32)
	inner := f.backend
	f.backend = hookBackend{inner, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
		if broken(job.Commit) {
			tries.Add(1)
			return Result{}, &Untold{Checks: []string{string(job.Check)}, Said: "no database"}
		}
		return inner.Run(ctx, job, out)
	}}
	return tries
}

// withinAnHour is eventually for what trib only does after some of its longer pauses.
func withinAnHour(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 360 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Second)
	}
	t.Errorf("not within an hour: %s", what)
}

// An outage for one piece of work, while others that don't need what is missing land.
func TestWorkIsNotHandedBackForACheckThatCouldNotTell(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		var down atomic.Bool
		down.Store(true)
		b.brokenFor(func(string) bool { return down.Load() })
		a.work("good", "fine", "")
		a.handOver()
		stop := b.watchEvery(10 * time.Second)
		defer stop()
		withinAnHour(t, "it is set aside", func() bool { return a.request("good").Tries >= triesAlone })
		// Main moves on without any check having passed, which says nothing about the outage.
		for _, name := range []string{"one", "two", "three"} {
			a.git("switch", "-q", "main")
			a.git("fetch", "-q", "origin")
			a.git("reset", "-q", "--hard", "origin/main")
			a.work(name+"-direct", name, "")
			a.git("push", "-q", "origin", "HEAD:main")
			time.Sleep(20 * time.Minute)
			if r := a.request("good"); r.State != QueueStateHeld || !strings.Contains(r.Why, "no database") {
				t.Fatalf("after %s: %+v", name, r)
			}
		}
		down.Store(false)
		withinAnHour(t, "it lands", func() bool { return strings.Contains(a.files(), "fine") })
	}, a, b)
}

// If a check passes for everything else, whoever made the work has to hear about it.
func TestWorkThatNoCheckCanTellAboutIsHandedBackInTheEnd(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		a.work("odd", "odd", "")
		odd := a.git("rev-parse", "HEAD")
		tries := b.brokenFor(func(commit string) bool { on, _ := b.repo.contains(commit, odd); return on })
		a.handOver()
		stop := b.watchEvery(10 * time.Second)
		defer stop()
		for _, name := range []string{"one", "two", "three", "four", "five", "six"} {
			a.git("switch", "-q", "main")
			a.work(name, name, "")
			a.handOver()
			withinAnHour(t, name+" lands", func() bool { return strings.Contains(a.files(), name) })
			time.Sleep(time.Minute)
		}
		withinAnHour(t, "it is handed back", func() bool { return a.request("odd").State == QueueStateReturned })
		if r := a.request("odd"); !strings.Contains(r.Why, "Nothing says that the work is wrong") || !strings.Contains(r.Why, "no database") {
			t.Errorf("returned = %+v", r)
		}
		if n := tries.Load(); n > 25 {
			t.Errorf("it was tried %d times", n)
		}
	}, a, b)
}

// The work fails, and then the check can't tell on main either. So the failure may not be
// its fault.
func TestWorkIsNotBlamedIfMainCouldNotTell(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		a.work("good", "fine", "")
		good := a.git("rev-parse", "HEAD")
		var down atomic.Bool
		down.Store(true)
		inner := b.backend
		b.backend = hookBackend{inner, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
			if !down.Load() {
				return inner.Run(ctx, job, out)
			}
			if on, _ := b.repo.contains(job.Commit, good); on {
				return Result{}, nil
			}
			return Result{}, &Untold{Checks: []string{string(job.Check)}, Said: "no database"}
		}}
		a.handOver()
		stop := b.watchEvery(10 * time.Second)
		defer stop()
		time.Sleep(time.Hour)
		if r := a.request("good"); r.State == QueueStateReturned {
			t.Fatalf("handed back: %+v", r)
		}
		down.Store(false)
		withinAnHour(t, "it lands", func() bool { return strings.Contains(a.files(), "fine") })
	}, a, b)
}

func TestWorkersPassOnThatACheckCouldNotTell(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	defer worker(t, a, address, "other=1", 1)()
	defer worker(t, a, address, "other=1", 1)()
	_, err := p.Run(t.Context(), b.unpushed("echo no database; exit 75", "fast"), io.Discard)
	if u := untold(err); u == nil || u.Said != "no database" {
		t.Errorf("err = %v", err)
	}
}
