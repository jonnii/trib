package engine

import (
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

func TestLandingPhases(t *testing.T) {
	at := time.Unix(1000, 0)
	clock := landingClock{start: at.Add(10 * time.Second), verification: 2 * time.Second}
	total, p := clock.split(at, at.Add(12500*time.Millisecond), 3*time.Second)
	if total != 12500*time.Millisecond || p != (LandingPhases{3 * time.Second, 7 * time.Second, 2 * time.Second, 500 * time.Millisecond}) {
		t.Fatalf("%v %+v", total, p)
	}
	_, p = clock.split(at, at.Add(11*time.Second), 20*time.Second)
	if p != (LandingPhases{10 * time.Second, 0, time.Second, 0}) {
		t.Fatal(p)
	}
	for _, bad := range []string{"", "approval=1s queue=0s verification=0s", "approval=1s queue=-1s verification=0s merge=1s", "approval=1s queue=0s verification=0s merge=0s merge=0s", "approval=1s queue=2s verification=0s merge=0s"} {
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
