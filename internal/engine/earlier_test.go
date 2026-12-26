package engine

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

// more commits a file on the branch that is checked out.
func (f *fixture) more(file string) (commit string) {
	f.t.Helper()
	f.write(file, "")
	f.git("add", "--all")
	f.git("commit", "-q", "-m", "add "+file)
	return f.git("rev-parse", "HEAD")
}

// letsGoOn says that the worker leaves work in line while its branch goes on.
func (f *fixture) letsGoOn() {
	f.t.Helper()
	report := asJSON(f.t, Worker{Updated: time.Now(), Capabilities: []string{goesOn}})
	if err := f.repo.publish(f.t.Context(), protocol.Workers+"main", report, true); err != nil {
		f.t.Fatal(err)
	}
}

func inQueue(q *Queue) string {
	var all []string
	for _, r := range q.Requests {
		all = append(all, r.Branch+" "+string(r.State))
	}
	return strings.Join(all, ", ")
}

func TestWorkStaysInLineWhileItsBranchGoesOn(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("work", "one", "")
	one := a.git("rev-parse", "HEAD")
	a.handOver()
	two := a.more("two")
	a.git("push", "-q", "origin", "work")

	q := a.queued()
	if got, want := inQueue(q), earlierName("work", one)+" waiting"; got != want {
		t.Fatalf("queue = %s, want %s", got, want)
	}
	if len(q.Branches) != 1 || q.Branches[0].Name != "work" || q.Branches[0].On != earlierName("work", one) {
		t.Errorf("branches = %+v", q.Branches)
	}
	a.handOver()
	three := a.more("three")
	a.handOver()
	q = a.queued()
	if got, want := inQueue(q), earlierName("work", one)+" waiting, "+earlierName("work", two)+" waiting, work waiting"; got != want {
		t.Fatalf("queue = %s, want %s", got, want)
	}
	for _, commit := range []string{one, two, three} {
		b.mustTick()
		if on, err := b.repo.contains(a.remoteMain(), commit); err != nil || !on {
			t.Fatalf("%s isn't on main yet: %v\n%s", short(commit), err, b.out)
		}
	}
	b.mustTick()
	if left := a.git("ls-remote", "origin", protocol.Requests+"*"); left != "" {
		t.Errorf("requests are left:\n%s", left)
	}
}

// Cloud agents can push only branches, and often have only one of their own.
func TestWorkStaysInLineWhereOnlyBranchesCanBePushed(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.refuse("refs/trib/requests/*")
	a.work("work", "one", "")
	one := a.git("rev-parse", "HEAD")
	a.handOver()
	a.more("two")
	a.handOver()
	if got, want := inQueue(a.queued()), earlierName("work", one)+" waiting, work waiting"; got != want {
		t.Fatalf("queue = %s, want %s", got, want)
	}
	for range 3 {
		b.mustTick()
	}
	if got, want := a.landed(), "work"; !strings.HasPrefix(got, want) || len(a.queued().Requests) != 0 {
		t.Errorf("landed %q, left %s", got, inQueue(a.queued()))
	}
	if left := a.git("ls-remote", "origin", "refs/heads/"+protocol.RequestBranches+"*"); left != "" {
		t.Errorf("requests are left:\n%s", left)
	}
}

func TestAnnouncingMoreLeavesWorkInLine(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("work", "one", "")
	one := a.git("rev-parse", "HEAD")
	a.handOver()
	if err := a.Start(context.Background(), "main", "What comes next"); err != nil {
		t.Fatal(err)
	}
	a.handOver() // No new commit, so the queued tip still has the branch name.
	if got, want := inQueue(a.queued()), "work waiting"; got != want {
		t.Fatalf("queue = %s, want %s", got, want)
	}
	b.mustTick()
	if on, _ := b.repo.contains(a.remoteMain(), one); !on {
		t.Errorf("it didn't land:\n%s", b.out)
	}
	b.wantBranches("work: What comes next, 0 commits")
}

func TestChangingOrDroppingWorkStillTakesItBack(t *testing.T) {
	for name, change := range map[string]func(a *fixture){
		"amended": func(a *fixture) {
			a.git("commit", "-q", "--amend", "-m", "something else")
			a.git("push", "-q", "--force", "origin", "work")
		},
		"dropped": func(a *fixture) {
			a.more("two")
			if err := a.Drop(context.Background(), "main"); err != nil {
				a.t.Fatal(err)
			}
		},
		"dropped, then gone on with": func(a *fixture) {
			if err := a.Drop(context.Background(), "main"); err != nil {
				a.t.Fatal(err)
			}
			a.more("two")
			a.git("push", "-q", "origin", "work")
		},
		"deleted": func(a *fixture) { a.git("push", "-q", "origin", ":work") },
	} {
		t.Run(name, func(t *testing.T) {
			a, b := twoMachines(t)
			b.letsGoOn()
			a.work("work", "one", "")
			a.handOver()
			before := a.remoteMain()
			change(a)
			if q := a.queued(); len(q.Requests) != 0 {
				t.Errorf("queue = %s", inQueue(q))
			}
			b.mustTick()
			if a.remoteMain() != before {
				t.Error("it landed")
			}
		})
	}
}

// What comes later may well be the fix, so what came back doesn't hold that up.
func TestLaterWorkIsTriedAfterEarlierWorkCameBack(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("work", "broken", "")
	a.handOver()
	b.mustTick()
	a.wantState("returned", "good failed")
	a.git("rm", "-q", "broken")
	a.more("fixed")
	a.git("push", "-q", "origin", "work")
	if got := inQueue(a.queued()); !strings.HasSuffix(got, " returned") {
		t.Fatalf("queue = %s", got)
	}
	a.handOver()
	if back, err := a.repo.cameBack(a.repo.submissionState("main")); err != nil || len(back) != 0 {
		t.Errorf("came back = %+v, %v, but what is in line has the fix", back, err)
	}
	b.mustTick()
	a.wantLanded("work")
}

func TestAnotherBranchWaitsForWhatItIsBuiltOn(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("below", "one", "")
	one := a.git("rev-parse", "HEAD")
	a.handOver()
	a.git("switch", "-q", "-c", "above")
	above := a.more("two")
	a.handOver()
	a.git("switch", "-q", "below")
	a.more("three")
	a.git("push", "-q", "origin", "below")
	if got, want := inQueue(a.queued()), earlierName("below", one)+" waiting, above waiting"; got != want {
		t.Fatalf("queue = %s, want %s", got, want)
	}
	b.mustTick()
	b.mustTick()
	if on, _ := b.repo.contains(a.remoteMain(), above); !on {
		t.Errorf("above didn't land:\n%s", b.out)
	}
}

func TestThePullRequestOfABranchThatGoesOn(t *testing.T) {
	u := &unlanded{of: map[string]string{"work@1": "work"}, tips: map[string]string{"work": "2", "work@1": "1"}}
	l := &lander{Trib: &Trib{}, branch: "main", report: QueueReport{Pulls: &Pulls{Open: map[string]adapter.Pull{"work": {Number: 7, URL: "https://example.com/7"}}}}}
	q := Request{SHA: "1", Branch: "work@1", Of: "work"}
	v, err := l.approval(u, &Config{}, "", q)
	if err != nil || v == nil || !strings.Contains(v.Why, "#7") {
		t.Errorf("verdict = %+v, %v", v, err)
	}
	if u.passBy(&l.report, []Request{q}); !u.passed["work@1"] {
		t.Error("it holds up what is on its branch now")
	}
}

// The branch can go on while trib checks what was handed over.
func TestABranchGoesOnWhileItsWorkIsChecked(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "one", "")
	one := a.git("rev-parse", "HEAD")
	a.handOver()
	l := lander{Trib: b.Trib, branch: "main"}
	work := b.queued().Requests
	a.more("two")
	a.git("push", "-q", "origin", "work")
	if _, changed, err := l.guardRequests(t.Context(), work); err != nil || changed {
		t.Errorf("changed = %t, %v", changed, err)
	}
	a.git("reset", "-q", "--hard", one+"^")
	a.more("other")
	a.git("push", "-q", "--force", "origin", "work")
	if _, changed, err := l.guardRequests(t.Context(), work); err != nil || !changed {
		t.Errorf("changed = %t, %v, though the work is gone", changed, err)
	}
}

// Else what fails only because the branch is broken goes ahead of what mends it, each time.
func TestPlaceIsNotKeptWhereTheBranchIsBroken(t *testing.T) {
	q := Request{Branch: "work", SHA: "a7b17df4", Time: time.Now()}
	l := lander{Trib: &Trib{}}
	l.out = io.Discard
	l.about = map[RequestID]Request{q.id(): q}
	l.handBack(Verdict{Request: q.id(), Why: "test failed once merged with main"})
	if len(l.report.Places) != 1 {
		t.Errorf("work that failed by itself has places %v", l.report.Places)
	}
	l.handBack(Verdict{Request: q.id(), Why: "test failed once merged with main, where test " + brokenAnyway})
	if len(l.report.Places) != 0 {
		t.Errorf("work that a broken branch failed has places %v", l.report.Places)
	}
}

func TestOnlyWhatWasPutFirstGoesFirst(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("other", "other", "")
	a.handOver()
	a.work("work", "one", "")
	one := earlierName("work", a.git("rev-parse", "HEAD"))
	a.prioritize("work", Priority{By: "Ann"})
	a.more("two")
	a.handOver()
	q := a.queued().Requests
	if len(q) != 3 || q[0].Branch != one || q[0].First == nil || q[1].Branch != "other" || q[2].First != nil {
		t.Fatalf("queue = %+v", q)
	}
	b.mustTick()
	q = a.queued().Requests
	if len(q) != 2 || q[0].Branch != "other" || q[1].First != nil {
		t.Errorf("after it landed, the queue is %+v", q)
	}
}

func TestAFixGoesFirstInsteadOfWhatItFixes(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("work", "broken", "")
	a.prioritize("work", Priority{By: "Ann"})
	b.mustTick()
	if q := a.request("work"); q.State != "returned" {
		t.Fatalf("work = %+v", q)
	}
	a.work("other", "other", "")
	a.handOver()
	a.git("switch", "-q", "work")
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "fix")
	a.handOver()
	if q := a.request("work"); q.First == nil || q.First.By != "Ann" {
		t.Errorf("the fix = %+v", q)
	}
	b.mustTick()
	a.wantLanded("work")
	events, err := a.Events("main")
	if err != nil {
		t.Fatal(err)
	}
	told := 0
	for _, e := range events {
		if e.Kind == WorkPrioritized {
			told++
		}
	}
	if told != 1 {
		t.Errorf("told %d times that it was put first", told)
	}
}

func TestTakingBackPriorityIsForAllOfABranch(t *testing.T) {
	a, b := twoMachines(t)
	b.letsGoOn()
	a.work("work", "one", "")
	a.prioritize("work", Priority{By: "Ann"})
	a.more("two")
	a.handOver()
	time.Sleep(time.Second) // requests have whole seconds
	a.prioritize("work", Priority{Undo: true})
	for _, q := range a.queued().Requests {
		if q.First != nil {
			t.Errorf("%s still goes first", q.Branch)
		}
	}
}

func TestQueueScanKeepsItsTipsAcrossFetch(t *testing.T) {
	a, b := twoMachines(t)
	a.work("topic", "first", "")
	a.handOver()
	scan := func() queueScan {
		t.Helper()
		if err := b.repo.fetch(t.Context(), "main"); err != nil {
			t.Fatal(err)
		}
		q, err := b.repo.scan("main", a.remoteMain())
		if err != nil || len(q.requests) != 1 {
			t.Fatalf("scan = %+v, %v", q, err)
		}
		return q
	}
	before := scan()
	next := a.more("next")
	a.git("push", "-q", "origin", "topic")
	after := scan()
	check := func(q queueScan, want string) {
		t.Helper()
		u, err := b.repo.indexTips("main", a.remoteMain(), q)
		if err != nil {
			t.Fatal(err)
		}
		branches := u.pendingBranches(nil)
		if want == next {
			if len(branches) != 1 || branches[0].Name != "topic" || branches[0].SHA != next {
				t.Errorf("expected only the new tip, got %v", branches)
			}
		} else if len(branches) != 0 {
			t.Errorf("later work leaked into the earlier scan: %v", branches)
		}
		if u.tips["topic"] != want || u.asks[before.requests[0].SHA] == "" {
			t.Errorf("tips %v, requests %v, want topic at %s with first request", u.tips, u.asks, want)
		}
	}
	check(before, before.requests[0].SHA)
	check(after, next)
}

func TestEarlierRequestsShareQueueHistory(t *testing.T) {
	a := newFixture(t)
	head := a.git("rev-parse", "HEAD")
	one, two, three := a.more("one"), a.more("two"), a.more("three")
	scan := queueScan{tips: []tip{{branch: "topic", sha: three}}}
	markers := []marker{{branch: "topic", head: one}, {branch: "topic", head: two}, {branch: "topic", head: head}}
	before := gitRuns(a.repo.Dir)
	if err := scan.includeEarlier(a.repo, "main", head, markers); err != nil {
		t.Fatal(err)
	}
	u, err := a.repo.indexTips("main", head, scan)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.tips) != 3 || u.tips[earlierName("topic", one)] != one || u.tips[earlierName("topic", two)] != two {
		t.Fatal(u.tips)
	}
	if got := gitRuns(a.repo.Dir) - before; got != 1 {
		t.Fatalf("used %d Git commands, want one history read", got)
	}
}

func TestEarlierRequestAcrossMergeChecksDropsOnTarget(t *testing.T) {
	f := newFixture(t)
	base := f.git("rev-parse", "HEAD")
	tree := f.git("rev-parse", "HEAD^{tree}")
	commit := func(message string, parents ...string) string {
		id, err := f.repo.commitTree(t.Context(), message, tree, parents...)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	handed := commit("original", base)
	other := commit("unrelated", base)
	target := commit("drop\n\n"+dropTrailer+": topic", base)
	merged := commit("merge", handed, target)
	scan := queueScan{tips: []tip{{branch: "topic", sha: merged}, {branch: "other", sha: other}}}
	before := gitRuns(f.repo.Dir)
	markers := []marker{{branch: "topic", head: handed}, {branch: "topic", head: other}, {branch: "topic", head: target}}
	if err := scan.includeEarlier(f.repo, "main", target, markers); err != nil {
		t.Fatal(err)
	}
	if len(scan.tips) != 2 {
		t.Fatalf("unexpected earlier work: %+v", scan.tips)
	}
	if got := gitRuns(f.repo.Dir) - before; got != 2 {
		t.Fatalf("used %d Git commands, want queue history and one drop check", got)
	}
}
