package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimitFollowsTheUsualTime(t *testing.T) {
	for _, tc := range []struct {
		c    plannedCheck
		want time.Duration
	}{
		{plannedCheck{typical: 200}, 10 * time.Minute},
		{plannedCheck{typical: 200, second: true}, 400 * time.Second},
		{plannedCheck{typical: 2}, 5 * time.Minute},
		{plannedCheck{}, 0},
		{plannedCheck{typical: 200, rank: 1}, 0},
		{plannedCheck{typical: 200, rank: 1, Limit: time.Minute}, time.Minute},
	} {
		if got := watchLimits.of(tc.c); got != tc.want {
			t.Errorf("%+v: limit %s, want %s", tc.c, got, tc.want)
		}
	}
	if got := (limits{}).of(plannedCheck{typical: 200}); got != 0 {
		t.Errorf("limit %s without limits", got)
	}
}

func TestACheckThatHangsIsStopped(t *testing.T) {
	a, b := healing(t, `checks:
  test:
    run: |
      trap 'echo it was waiting for a lock; kill $!; exit 0' QUIT
      test ! -e hang || { sleep 60 & wait; }
    limit: 1s
stages:
  - name: fast
    checks: [test]
`)
	b.reverts = false
	a.work("bad", "hang", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
	stop()
	r := a.request("bad")
	if !strings.Contains(r.Why, "trib stopped test after 1") || !strings.Contains(r.Why, "its limit in trib.yaml") {
		t.Errorf("why = %q", r.Why)
	}
	if !strings.Contains(r.Log, "it was waiting for a lock") || !strings.Contains(r.Log, "trib stopped test") {
		t.Errorf("output = %q", r.Log)
	}
}

// secondWaits is a check that fails with some work, and the second time not before there is
// a file. It passes then if that says so.
func secondWaits(dir string) string {
	return `checks:
  test:
    run: test ! -e bad || { test -e ` + dir + `/once || { touch ` + dir + `/once; exit 1; }; until test -s ` + dir + `/go; do sleep 0.02; done; grep -q pass ` + dir + `/go; }
  other:
    run: test ! -e bad || echo other >> LOG
stages:
  - name: fast
    checks: [test, other]
`
}

func TestOtherWorkLandsDuringASecondTry(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"pass", "fail"} {
		t.Run(answer, func(t *testing.T) {
			dir := t.TempDir()
			a, b := healing(t, secondWaits(dir))
			b.reverts, b.patience, b.drain = false, 0, time.Minute // as in production
			a.work("bad", "bad", "")
			if err := a.Prioritize(t.Context(), "main", "", Priority{By: "Ada"}); err != nil {
				t.Fatal(err)
			}
			stop := b.watch()
			eventually(t, "it is tried again", func() bool { return strings.Contains(a.request("bad").Why, tryingAgain) })
			a.work("fine", "fine", "")
			a.handOver()
			eventually(t, "other work lands", func() bool { return strings.Contains(a.files(), "fine") })
			if r := a.request("bad"); r.State != QueueStateHeld || r.First == nil {
				t.Errorf("meanwhile = %+v", r)
			}
			if err := os.WriteFile(dir+"/go", []byte(answer), 0o644); err != nil {
				t.Fatal(err)
			}
			if answer == "pass" {
				eventually(t, "it lands", func() bool { return strings.Contains(a.files(), "bad") })
			} else {
				eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
			}
			stop()
			if answer == "pass" {
				return
			}
			if r := a.request("bad"); strings.Join(r.Checks, " ") != "test" || strings.Contains(r.Why, tryingAgain) {
				t.Errorf("returned = %+v", r)
			}
			if t.Failed() {
				t.Logf("got:\n%s", b.out)
			}
		})
	}
}

func TestASecondTryCountsIfNothingElseLanded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/go", []byte("pass"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, b := healing(t, secondWaits(dir))
	onFakeClock(t, func(t *testing.T) {
		b.reverts, b.patience, b.drain = false, 0, time.Minute // as in production
		a.work("bad", "bad", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "it lands", func() bool { return strings.Contains(a.files(), "bad") })
		stop()
		if ran := a.ran(); ran != "other" {
			t.Errorf("ran %q, want other once\n%s", ran, b.out)
		}
	}, a, b)
}

func TestWorkIsHandedBackIfItCanNotBeTriedOnceMore(t *testing.T) {
	a, b := healing(t, secondWaits(t.TempDir()))
	b.reverts, b.patience, b.drain = false, 0, time.Minute // as in production
	inner := b.backend
	var ran atomic.Int32
	b.backend = hookBackend{b.backend, func(ctx context.Context, job Job, out io.Writer) (Result, error) {
		if job.Check == "test" && ran.Add(1) > 1 {
			return Result{}, errors.New("no worker")
		}
		return inner.Run(ctx, job, out)
	}}
	a.work("bad", "bad", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
	stop()
	if r := a.request("bad"); !strings.Contains(r.Why, "couldn't try that once more: test: no worker") || len(r.Checks) != 1 {
		t.Errorf("returned = %+v", r)
	}
	if n := ran.Load(); n != 1+probeTries {
		t.Errorf("ran %d times:\n%s", n, b.out)
	}
}
