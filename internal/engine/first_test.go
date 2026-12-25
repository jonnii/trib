package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

func (f *fixture) prioritize(branch string, p Priority) {
	f.t.Helper()
	if err := f.Prioritize(context.Background(), "main", branch, p); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) request(branch string) Request {
	f.t.Helper()
	for _, q := range f.queued().Requests {
		if q.Branch == branch {
			return q
		}
	}
	f.t.Fatalf("%s isn't in the queue: %+v", branch, f.queued().Requests)
	return Request{}
}

func TestWhatIsPutFirstLandsFirst(t *testing.T) {
	a, b := twoMachines(t)
	a.work("refactor", "code", "refactored")
	a.earlierRequest()
	a.handOver()
	a.work("other", "else", "")
	a.handOver()
	a.work("batching", "code", "batches")
	a.handOver()
	handed := a.request("batching").Time

	a.git("switch", "-q", "other") // anybody can ask, from anywhere
	a.prioritize("batching", Priority{By: "Ann", Why: "it is held up"})
	q := a.queued().Requests
	if q[0].Branch != "batching" || q[0].First == nil || q[0].First.By != "Ann" || q[0].First.Why != "it is held up" || q[1].First != nil {
		t.Fatalf("queue = %+v", q)
	}
	if !q[0].Time.Equal(handed) {
		t.Errorf("handed over at %s, want %s as before", q[0].Time, handed)
	}

	b.mustTick()
	a.wantLanded("batching") // and nothing else with it
	if q := a.request("refactor"); q.State != "held" || q.Way == nil || q.Way.Branch != "batching" || q.Way.Title != "add code" || !strings.Contains(q.Why, "code") {
		t.Errorf("refactor = %+v", q)
	}
	b.mustTick()
	a.wantLanded("batching other")
	if q := a.request("refactor"); q.State != "returned" || !strings.Contains(q.Why, "conflicts with main") || q.Way == nil {
		t.Errorf("refactor = %+v", q)
	}
	events, err := a.Events("main")
	if err != nil {
		t.Fatal(err)
	}
	told := 0
	for _, e := range events {
		if e.Kind == WorkPrioritized {
			told++
			if got := e.String(); got != "put first by Ann: add code (batching): it is held up" {
				t.Errorf("said %q", got)
			}
		}
	}
	if told != 1 {
		t.Errorf("wrote it down %d times", told)
	}
	var rep QueueReport
	if err := a.repo.readReport(protocol.Queue+"main", &rep); err != nil || len(rep.First) > 0 {
		t.Errorf("still first after landing: %+v, %v", rep.First, err)
	}
}

// Handing over again after a fix is what makes this worth having for a change that keeps
// running into others.
func TestWhatIsPutFirstStaysSoUntilItLands(t *testing.T) {
	a, b := twoMachines(t)
	a.work("landed", "code", "one")
	a.work("batching", "code", "two")
	a.handOver()
	a.git("switch", "-q", "landed")
	a.git("push", "-q", "origin", "landed:main")
	b.mustTick()
	if q := a.request("batching"); q.State != "returned" {
		t.Fatalf("batching = %+v", q)
	}
	a.prioritize("batching", Priority{By: "Ann"})
	b.mustTick()
	if q := a.request("batching"); q.State != "returned" || q.First == nil {
		t.Fatalf("batching = %+v", q)
	}
	a.work("late", "code", "three")
	a.handOver()
	b.mustTick()
	if q := a.request("late"); q.State != "held" || q.Way == nil {
		t.Fatalf("late = %+v", q)
	}
	a.git("switch", "-q", "batching")
	a.git("fetch", "-q", "origin")
	a.git("merge", "-q", "-s", "ours", "-m", "merge main", "origin/main")
	a.git("push", "-q", "origin", "batching")
	b.mustTick() // it isn't handed over now, but somebody is at it
	a.wantLanded("")
	a.handOver()
	if q := a.queued().Requests; q[0].Branch != "batching" || q[0].First == nil {
		t.Fatalf("queue = %+v", q)
	}
	b.mustTick()
	a.wantLanded("batching")
}

func TestNobodyWaitsForeverForWhatIsPutFirst(t *testing.T) {
	a, b := twoMachines(t)
	a.work("landed", "code", "one")
	a.work("batching", "code", "two")
	a.handOver()
	a.prioritize("", Priority{By: "Ann"})
	a.git("push", "-q", "origin", "landed:main")
	b.mustTick()
	b.mustTick()
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "late", "origin/main")
	a.write("code", "three")
	a.git("commit", "-q", "-m", "late")
	a.handOver()
	var rep QueueReport
	if _, _, err := b.sync(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	if err := b.repo.readReport(protocol.Queue+"main", &rep); err != nil {
		t.Fatal(err)
	}
	f := rep.First["batching"]
	if f.Away == nil {
		t.Fatalf("first = %+v", rep.First)
	}
	long := time.Now().Add(-2 * keepsWaiting)
	f.Away = &long
	rep.First["batching"] = f
	l := &lander{Trib: newTrib(b.repo, b.backend, b.out), branch: "main", report: rep, loaded: true}
	if _, err := l.next(t.Context(), "origin/main"); err != nil {
		t.Fatal(err)
	}
	a.wantLanded("late")
}

func TestWhatIsPutFirstBringsWhatItBuildsOn(t *testing.T) {
	a, b := twoMachines(t)
	a.work("other", "else", "")
	a.earlierRequest()
	a.handOver()
	a.onTop("bottom", "origin/main", "one")
	a.handOver()
	a.onTop("top", "bottom", "two")
	a.prioritize("", Priority{By: "Ann"}) // hands it over too
	q := a.queued().Requests
	if len(q) != 3 || q[0].Branch != "bottom" || q[0].First == nil || q[0].First.For != "top" || q[1].Branch != "top" || q[1].First.For != "" {
		t.Fatalf("queue = %+v", q)
	}
	b.mustTick()
	a.wantLanded("bottom top")
	b.mustTick()
	a.wantLanded("bottom top other")
}

func TestOnlyExplicitPriorityIsRemembered(t *testing.T) {
	u := &unlanded{
		tips:    map[string]string{"bottom": "1", "top": "2"},
		parents: map[string][]string{"1": nil, "2": {"1"}},
		below:   map[string]map[string]bool{},
	}
	now := time.Now()
	q := []Request{
		{Branch: "bottom", SHA: "1"},
		{Branch: "top", SHA: "2", asksFirst: &First{By: "Ann", Time: now}},
	}
	l := &lander{report: QueueReport{Returned: []Verdict{{Request: q[1].id()}}}}
	l.line(u, q)
	if f := l.first["bottom"]; f.For != "top" || f.By != "Ann" || f.Away != nil {
		t.Errorf("inherited priority = %+v", f)
	}
	if f := l.report.First["top"]; len(l.report.First) != 1 || f.For != "" || f.By != "Ann" || f.Away == nil {
		t.Errorf("remembered priority = %+v", l.report.First)
	}

	q[1].asksFirst = &First{Time: now.Add(time.Second)}
	l.line(u, q)
	if len(l.first) != 0 || len(l.report.First) != 0 {
		t.Errorf("after taking back priority, first = %+v, remembered = %+v", l.first, l.report.First)
	}
}

func TestPuttingWorkFirstCanBeTakenBack(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("one", "one", "")
		a.earlierRequest()
		a.handOver()
		a.work("two", "two", "")
		a.handOver()
		a.prioritize("two", Priority{By: "Ann"})
		b.watch()() // it is written down
		a.work("three", "three", "")
		if err := a.Prioritize(t.Context(), "main", "three", Priority{Undo: true}); err == nil {
			t.Error("took back what nobody asked for")
		}
		if a.landed() == "" {
			a.prioritize("two", Priority{Undo: true})
			if q := a.queued().Requests; q[0].Branch != "one" || q[1].First != nil {
				t.Errorf("queue = %+v", q)
			}
		}
		a.git("push", "-q", "origin", "three")
		a.git("switch", "-q", "one")
		if err := a.Prioritize(t.Context(), "main", "three", Priority{By: "Ann"}); err == nil || !strings.Contains(err.Error(), "isn't handed over") {
			t.Errorf("err = %v", err)
		}
		report := asJSON(t, Worker{Updated: time.Now(), OnlyChecks: true})
		if err := b.repo.publish(t.Context(), protocol.Workers+"main", report, true); err != nil {
			t.Fatal(err)
		}
		if err := a.Prioritize(t.Context(), "main", "one", Priority{By: "Ann"}); err == nil || !strings.Contains(err.Error(), "needs trib watch -land") {
			t.Errorf("err = %v", err)
		}
	}, a, b)
}

// What is being checked could land and be in the way.
func TestWhatIsBeingCheckedMakesWay(t *testing.T) {
	a, b := twoMachines(t)
	a.checking("echo ran >>LOG; test ! -e slow || until test -e LOG.go; do sleep 0.05; done")
	a.git("commit", "-q", "-am", "wait")
	a.git("push", "-q", "origin", "main")
	a.work("refactor", "code", "refactored")
	a.write("slow", "")
	a.git("commit", "-q", "-m", "slow")
	a.handOver()
	b.overtakeEvery = 100 * time.Millisecond
	stop := b.watch()
	defer stop()
	eventually(t, "it is being checked", func() bool { return a.request("refactor").State == "checking" })
	a.work("batching", "code", "batches")
	a.prioritize("", Priority{By: "Ann"})
	eventually(t, "the other one lands", func() bool { return a.landed() == "batching" })
	if err := os.WriteFile(a.log+".go", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is handed back", func() bool { q := a.request("refactor"); return q.State == "returned" && q.Way != nil })
}

// What is put first goes by itself, also while trib tries several groups at once.
func TestGroupsLeaveWhatIsPutFirstAlone(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("one", "one", "")
	a.handOver()
	q := []Request{{Branch: "one", SHA: "1"}, {Branch: "two", SHA: "2"}}
	l := &lander{Trib: a.Trib, branch: "main"}
	g := &groups{lander: l, most: 4}
	if !g.useful("head", q) {
		t.Fatal("groups aren't used at all")
	}
	l.first = map[string]First{"two": {By: "Ann"}}
	if g.useful("head", q) {
		t.Error("tries groups beside what goes first")
	}
}
