package engine

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

func TestLandingPhases(t *testing.T) {
	at := time.Unix(1000, 0)
	clock := landingClock{start: at.Add(10 * time.Second), verification: 2 * time.Second}
	total, p := clock.split(at, at.Add(12500*time.Millisecond), 3*time.Second)
	if total != 12500*time.Millisecond || p != (LandingPhases{3 * time.Second, 7 * time.Second, 2 * time.Second, 500 * time.Millisecond, 0}) {
		t.Fatalf("%v %+v", total, p)
	}
	_, p = clock.split(at, at.Add(11*time.Second), 20*time.Second)
	if p != (LandingPhases{10 * time.Second, 0, time.Second, 0, 0}) {
		t.Fatal(p)
	}
	for _, bad := range []string{"", "approval=1s queue=0s verification=0s", "approval=1s queue=-1s verification=0s merge=1s", "approval=1s queue=0s verification=0s merge=0s merge=0s", "approval=1s queue=2s verification=0s merge=0s", "approval=0s queue=1s verification=0s merge=0s retries=-1s", "approval=0s queue=1s verification=0s merge=0s retries=2s", "approval=0s queue=1s verification=0s merge=0s retries=0s retries=0s"} {
		if readPhases(bad, 1) != nil {
			t.Error(bad)
		}
	}
}

func TestLandingRecordsApprovalWait(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	b.pulls(adapter.Pull{Branch: "work"})
	a.handOver()
	b.mustTick()
	a.wantState("held", "needs a person's approval")
	b.pulls(adapter.Pull{Branch: "work", Reviews: approved(a.git("rev-parse", "work"))})
	b.mustTick()
	a.wantLanded("work")
	head := a.queued().Landed[0].Commit
	times, _, err := a.LandingTimes([]Commit{{SHA: head}}, "")
	if err != nil || len(times) == 0 || times[0].Phases == nil || times[0].Phases.Approval <= 0 {
		t.Fatalf("times %+v err %v", times, err)
	}
}

// slowBackend takes a while for each check.
type slowBackend struct {
	Backend
	takes time.Duration
}

func (s slowBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	time.Sleep(s.takes)
	return s.Backend.Run(ctx, job, out)
}

func TestLandingRecordsFailedTries(t *testing.T) {
	for name, groups := range map[string]int{"one run at a time": 0, "groups": 2} {
		t.Run(name, func(t *testing.T) {
			a, b := twoMachines(t)
			onFakeClock(t, func(t *testing.T) {
				b.mustTick() // so that main is known to pass
				b.backend = slowBackend{b.backend, 2 * time.Second}
				b.together = groups
				retries := func(branch string) time.Duration {
					t.Helper()
					for _, l := range a.queued().Landed {
						if l.Branch != branch {
							continue
						}
						times, _, err := a.LandingTimes([]Commit{{SHA: l.Commit}}, "")
						if err != nil || len(times) == 0 || times[0].Phases == nil {
							t.Fatalf("times %+v err %v", times, err)
						}
						return times[0].Phases.Retries
					}
					t.Fatalf("%s hasn't landed\n%s", branch, b.out)
					return 0
				}
				land := func(landed, back int, files ...string) {
					t.Helper()
					for _, file := range files {
						a.work(file, file, "")
						a.handOver()
					}
					// Git has the real time, and this clock stood still while git ran. Work
					// can't be tried before it was handed over.
					for _, r := range a.queued().Requests {
						time.Sleep(time.Until(r.Time.Add(time.Second)))
					}
					stop := b.watch()
					patiently(t, "the queue is done", func() bool {
						a.git("fetch", "-q", "origin")
						q := a.queued()
						n := 0
						for _, r := range q.Requests {
							if r.State == "returned" {
								n++
							}
						}
						return len(q.Landed) == landed && n == back
					})
					stop()
				}
				land(1, 0, "alone")
				if took := retries("alone"); took != 0 {
					t.Errorf("work that landed at once spent %s on tries that failed", took)
				}
				land(2, 1, "good", "broken")
				if took := retries("good"); took < 2*time.Second || took > 20*time.Second {
					t.Errorf("work that failed among other work spent %s on tries that failed", took)
				}
				var report QueueReport
				if err := a.repo.readReport(protocol.Queue+"main", &report); err != nil {
					t.Fatal(err)
				}
				if len(report.Retried) > 1 { // what was handed back is still in line
					t.Error("still counts for work that landed")
				}
			}, a, b)
		})
	}
}
