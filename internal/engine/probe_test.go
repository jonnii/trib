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

// probeBackend holds up checks of one commit until it may go on.
type probeBackend struct {
	Backend
	commit string
	open   chan struct{}
}

func (b probeBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	if job.Commit == b.commit {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-b.open:
		}
	}
	return b.Backend.Run(ctx, job, out)
}

// hookBackend runs checks its own way.
type hookBackend struct {
	Backend
	run func(context.Context, Job, io.Writer) (Result, error)
}

func (b hookBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	return b.run(ctx, job, out)
}

func TestOtherWorkIsCheckedWhileTheEnvironmentIs(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		open := make(chan struct{})
		b.backend = probeBackend{b.backend, a.remoteMain(), open}
		a.work("bad", "broken", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "it is set aside", func() bool { return a.request("bad").State == QueueStateHeld })
		if r := a.request("bad"); len(r.Checks) != 1 || !strings.HasSuffix(r.Why, makingSure) {
			t.Errorf("held = %+v", r)
		}
		a.git("switch", "-q", "main")
		a.work("good", "fine", "")
		a.handOver()
		eventually(t, "the other lands", func() bool { return strings.Contains(a.files(), "fine") })
		if r := a.request("bad"); r.State != QueueStateHeld {
			t.Errorf("without an answer: %+v", r)
		}
		close(open)
		eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
		stop()
		if r := a.request("bad"); strings.Contains(r.Why, "environment") || len(r.Checks) != 1 {
			t.Errorf("returned = %+v", r)
		}
	}, a, b)
}

// In production Watch drains, and then every turn has a context of its own.
func TestAProbeOutlivesTheTurnThatStartedIt(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		b.drain = time.Second
		open := make(chan struct{})
		b.backend = probeBackend{b.backend, a.remoteMain(), open}
		a.work("bad", "broken", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "it is set aside", func() bool { return a.request("bad").State == QueueStateHeld })
		a.git("switch", "-q", "main")
		a.work("good", "fine", "")
		a.handOver()
		eventually(t, "the other lands", func() bool { return strings.Contains(a.files(), "fine") })
		if r := a.request("bad"); r.State != QueueStateHeld {
			t.Errorf("without an answer: %+v", r)
		}
		close(open)
		eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
		stop()
		if out := b.out.String(); strings.Contains(out, "canceled") || strings.Contains(out, "can't") {
			t.Errorf("got:\n%s", out)
		}
	}, a, b)
}

func TestShutdownDoesNotHandBackWhatAProbeIsAbout(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	b.drain = 5 * time.Second
	main := a.remoteMain()
	a.work("bad", "broken", "")
	a.handOver()
	a.git("switch", "-q", "main")
	a.work("good", "fine", "")
	good := a.git("rev-parse", "HEAD")
	onFakeClock(t, func(t *testing.T) {
		inner := b.backend
		reached, open := make(chan struct{}, 1), make(chan struct{})
		b.backend = hookBackend{b.backend, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
			if job.Commit == main {
				<-ctx.Done()
				return Result{}, ctx.Err()
			}
			if on, _ := b.repo.contains(job.Commit, good); on {
				select {
				case reached <- struct{}{}:
				default:
				}
				<-open
			}
			return inner.Run(ctx, job, out)
		}}
		stop := b.watch()
		eventually(t, "it is set aside", func() bool { return a.request("bad").State == QueueStateHeld })
		a.handOver()
		<-reached
		go func() {
			time.Sleep(500 * time.Millisecond) // the probe is over, and the landing goes on
			close(open)
		}()
		stop()
		if strings.Contains(b.out.String(), "handed back") {
			t.Errorf("got:\n%s", b.out)
		}
	}, a, b)
}

func TestWorkIsHandedBackIfTheEnvironmentCanNotBeChecked(t *testing.T) {
	for _, problem := range []error{errors.New("no worker"), context.Canceled} {
		t.Run(problem.Error(), func(t *testing.T) {
			a, b := twoMachines(t)
			if err := b.run(); err != nil {
				t.Fatal(err)
			}
			main, inner := a.remoteMain(), b.backend
			var ran atomic.Int32
			b.backend = hookBackend{b.backend, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
				if job.Commit == main {
					ran.Add(1)
					return Result{}, problem
				}
				return inner.Run(ctx, job, out)
			}}
			a.work("bad", "broken", "")
			a.handOver()
			stop := b.watch()
			eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
			a.git("switch", "-q", "main")
			a.work("good", "fine", "")
			a.handOver()
			eventually(t, "the other lands", func() bool { return strings.Contains(a.files(), "fine") })
			stop()
			if r := a.request("bad"); !strings.Contains(r.Why, problem.Error()) || len(r.Checks) != 1 {
				t.Errorf("returned = %+v", r)
			}
			if n := ran.Load(); n != probeTries || strings.Contains(b.out.String(), "can't land") {
				t.Errorf("tried %d times:\n%s", n, b.out)
			}
		})
	}
}

func TestWithdrawnWorkIsNotHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		b.backend = probeBackend{b.backend, a.remoteMain(), nil}
		a.work("bad", "broken", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "it is set aside", func() bool { return a.request("bad").State == QueueStateHeld })
		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "mend it")
		if err := a.land(); err != nil {
			t.Errorf("%v\n%s", err, b.out)
		}
		stop()
		if strings.Contains(b.out.String(), "handed back") {
			t.Errorf("got:\n%s", b.out)
		}
	}, a, b)
}

const quickAndSlow = `checks:
  quick:
    run: test ! -e broken
  slow:
    run: test ! -e wait || sleep 60
stages:
  - name: fast
    checks: [slow, quick]
`

func TestAFailureStopsSlowerChecks(t *testing.T) {
	a, b := healing(t, quickAndSlow)
	b.reverts, b.grace = false, 100*time.Millisecond
	b.logger = serviceLogger(b.Trib.out, "watcher")
	a.work("bad", "broken", "")
	a.write("wait", "")
	a.git("commit", "-q", "-m", "slow")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
	stop()
	if logs := b.out.String(); !strings.Contains(logs, `"event":"check.canceled"`) || !strings.Contains(logs, `"failed_checks":["quick"]`) {
		t.Errorf("missing cancellation cause in %s", logs)
	}
	if r := a.request("bad"); strings.Join(r.Checks, " ") != "quick" || !strings.Contains(r.Why, "trib stopped slow early") {
		t.Errorf("returned = %+v", r)
	}
}

func TestAFlukeThatStoppedOtherChecksIsNotHandedBack(t *testing.T) {
	flag := t.TempDir() + "/failed"
	a, b := healing(t, `checks:
  quick:
    run: test ! -e fluke || test -e `+flag+` || { touch `+flag+`; exit 1; }
  slow:
    run: test ! -e fluke || { sleep 2; echo slow >> LOG; }
stages:
  - name: fast
    checks: [slow, quick]
`)
	b.reverts, b.grace = false, 10*time.Millisecond
	b.clean = true // nothing is kept, so a check doesn't try again by itself
	a.work("work", "fluke", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it lands", func() bool { return strings.Contains(a.files(), "fluke") })
	stop()
	if ran := a.ran(); ran != "slow" {
		t.Errorf("ran %q, want slow to finish once", ran)
	}
	if !strings.Contains(b.out.String(), "stop  slow") || strings.Contains(b.out.String(), "handed back") {
		t.Errorf("got:\n%s", b.out)
	}
}

func TestWorkOnTopOfWhatFailedWaitsWithIt(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		b.backend = probeBackend{b.backend, a.remoteMain(), nil}
		a.work("parent", "broken", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "it is set aside", func() bool { return a.request("parent").State == QueueStateHeld })
		a.git("switch", "-q", "-c", "child", "parent")
		a.write("fine", "")
		a.git("rm", "-q", "broken") // so it would pass, and bring its parent along
		a.git("commit", "-q", "-m", "mend it")
		a.handOver()
		eventually(t, "the child waits", func() bool { return a.request("child").State == QueueStateHeld })
		stop()
		if strings.Contains(a.files(), "fine") {
			t.Errorf("the child landed:\n%s", b.out)
		}
	}, a, b)
}

// recoverBackend has the environment recover once a commit has failed because of it.
type recoverBackend struct {
	Backend
	commit string
	mend   func()
}

func (b recoverBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	res, err := b.Backend.Run(ctx, job, out)
	if err == nil && !res.Passed && job.Commit == b.commit {
		b.mend()
	}
	return res, err
}

func TestWorkIsNotBlamedForAnOutageThatJustEnded(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("one", "one", "")
		a.handOver()
		down(true)
		b.backend = recoverBackend{b.backend, a.remoteMain(), func() { down(false) }}
		stop := b.watch()
		eventually(t, "the work lands", func() bool { return a.files() == "one trib.yaml" })
		stop()
		unharmed(t, b)
		if !strings.Contains(b.out.String(), "tried again") {
			t.Errorf("got:\n%s", b.out)
		}
	}, a, b)
}

func TestMatchingFailuresWhenTheOutageEndsBeforeTheProbe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		recovers, different bool
		wantRuns            int32
	}{
		{"recovered", true, false, 6},
		{"still broken", false, false, 8},
		{"unrelated failures", false, true, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := healing(t, `checks:
  a: echo a
  b: echo b
stages: [{name: fast, checks: [a, b]}]
`)
			main := a.remoteMain()
			var probed atomic.Bool
			var runs atomic.Int32
			b.backend = hookBackend{b.backend, func(_ context.Context, job Job, out io.Writer) (Result, error) {
				if job.Commit == main {
					probed.Store(true)
					return Result{Passed: true}, nil
				}
				runs.Add(1)
				if tc.recovers && probed.Load() {
					return Result{Passed: true}, nil
				}
				if tc.different {
					io.WriteString(out, string(job.Check))
				}
				io.WriteString(out, "database unavailable\n")
				return Result{}, nil
			}}
			a.work("work", "change", "")
			stop := b.watch()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := a.Land(ctx, "main", LandOptions{Wait: WaitOptions{Interval: 20 * time.Millisecond}})
			stop()
			if tc.recovers && err != nil || !tc.recovers && !errors.Is(err, ErrReturned) {
				t.Fatalf("landing: %v\n%s", err, b.out)
			}
			if (a.remoteMain() != main) != tc.recovers || runs.Load() != tc.wantRuns {
				t.Fatalf("wrong landing after %d checks:\n%s", runs.Load(), b.out)
			}
		})
	}
}

func TestAProbeGetsTheNextFreeWorker(t *testing.T) {
	_, b := twoMachines(t)
	p, _ := pooled(t, b)
	head := b.git("rev-parse", "HEAD")
	l := &lander{Trib: b.Trib, branch: "main", stage: "fast", probed: make(bell, 1)}
	config, err := b.repo.config(head)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := config.Stage("fast")
	if err != nil {
		t.Fatal(err)
	}
	checks, err := b.planChecks(config, stage, head, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.startProbe(t.Context(), &probe{commit: head, check: checks[0]})
	defer func() { l.dropProbes(); l.searches.wg.Wait() }()
	eventually(t, "it waits, as urgent", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.waiting) == 1 && p.waiting[0].job.Urgent
	})
}

func TestSlowCheckRecoversDuringConfirmation(t *testing.T) {
	a, b, _ := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		b.patience = 0
		var runs atomic.Int32
		b.backend = hookBackend{b.backend, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
			n := runs.Add(1)
			time.Sleep(35 * time.Second)
			return Result{Passed: n > 2, Run: 35 * time.Second}, nil
		}}
		a.work("one", "one", "")
		a.handOver()
		stop := b.watch()
		inTheEnd(t, "the work lands after the outage", func() bool { return strings.Contains(a.files(), "one") })
		stop()
		if a.returned() != "" {
			t.Fatalf("returned good work: %s", b.out)
		}
	}, a, b)
}
