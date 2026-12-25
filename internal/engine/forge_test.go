package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/config"
)

// withForge makes the remote's main use an adapter for the forge.
func withForge(t *testing.T, more string) (a, b *fixture) {
	a, b = twoMachines(t)
	a.write("trib.yaml", a.git("show", "HEAD:trib.yaml")+"\nadapters:\n  forge: test\n"+more)
	a.git("commit", "-q", "-m", "use a forge")
	a.git("push", "-q", "origin", "main")
	b.pulls()
	return a, b
}

// pulls sets which pull requests are open. Without a base, they go into main.
func (f *fixture) pulls(open ...adapter.Pull) {
	f.t.Helper()
	for i := range open {
		if open[i].Into == "" {
			open[i].Into = "main"
		}
		open[i].Number, open[i].URL = i+1, "https://forge.example/"+open[i].Branch
	}
	data, err := json.Marshal(adapter.PullsAnswer{Pulls: open})
	if err != nil {
		f.t.Fatal(err)
	}
	f.answers("pulls", string(data))
}

func (f *fixture) mustTick() {
	f.t.Helper()
	if err := f.tick(); err != nil {
		f.t.Fatal(err)
	}
}

// wantState checks how the only work in line is doing.
func (f *fixture) wantState(state QueueState, why string) {
	f.t.Helper()
	q := f.queued()
	if len(q.Requests) != 1 || q.Requests[0].State != state || !strings.Contains(q.Requests[0].Why, why) {
		f.t.Fatalf("queue = %+v, want %s because %q", q.Requests, state, why)
	}
}

func (f *fixture) wantLanded(branches string) {
	f.t.Helper()
	if got := f.landed(); got != branches {
		f.t.Fatalf("landed %q, want %q; queue = %+v", got, branches, f.queued().Requests)
	}
}

func approved(commits ...string) (reviews []adapter.Review) {
	for _, c := range commits {
		reviews = append(reviews, adapter.Review{By: "ann", Says: adapter.Approved, Commit: c})
	}
	return reviews
}

// Check one pass of land -wait against the action shown by reconcile.
func (f *fixture) wantReviewStep(want string) {
	t := f.t
	t.Helper()
	rows, err := f.Reconcile(t.Context(), "main", nil)
	if err != nil || len(rows) != 1 || !strings.Contains(rows[0].Next, want) {
		t.Fatalf("reconcile = %+v, %v, want %q", rows, err, want)
	}
	r := rows[0]
	f.out.Reset()
	done, err := f.answer(t.Context(), "main", r.Branch, r.SHA, newLandProgress(f.Trib.out), true)
	var wantErr error
	if r.State == "returned" {
		wantErr = ErrReturned
	}
	if done != (wantErr != nil) || !errors.Is(err, wantErr) {
		t.Fatalf("answer for %s: done=%v err=%v", r.State, done, err)
	}
	out := f.out.String()
	if !strings.Contains(out, r.Next) || strings.Contains(out, "-again") || strings.Contains(out, "resubmit") {
		t.Errorf("want only review advice %q, got %q", r.Next, out)
	}
}

func TestAPullRequestWaitsForAnApproval(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	first := a.git("rev-parse", "work")
	b.pulls(adapter.Pull{Branch: "work", Title: "Add one"})
	b.mustTick()
	if q := a.queued(); len(q.Branches) != 1 || q.Branches[0].Pull == nil || q.Branches[0].Pull.State != "review" || q.Forge.From != "test" {
		t.Errorf("queue = %+v", q)
	}
	asked, _ := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asked-pulls"))
	if want := `{"version":1,"ask":"pulls","remote":"origin","target":"main","branches":["work"]}`; string(asked) != want {
		t.Errorf("asked %s, want %s", asked, want)
	}
	a.handOver()
	b.mustTick()
	a.wantState("held", "pull request #1 needs a person's approval: https://forge.example/work")
	a.wantReviewStep("Get approval for pull request #1")

	// A new submission that changes files needs a fresh approval.
	a.write("sneaked", "")
	a.git("commit", "-q", "-m", "more")
	a.handOver()
	b.pulls(adapter.Pull{Branch: "work", Reviews: approved(first)})
	b.mustTick()
	a.wantState("held", "has changed since ann approved it")

	b.pulls(adapter.Pull{Branch: "work", Reviews: approved(a.git("rev-parse", "work"))})
	a.git("commit", "-q", "--allow-empty", "-m", "take it back")
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
}

func TestWorkWithoutAPullRequestJustLands(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
}

func TestWorkIsHandedBackIfSomeoneAsksForChanges(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	a.handOver()
	head := a.git("rev-parse", "work")
	b.pulls(adapter.Pull{Branch: "work", Reviews: append(approved(head), adapter.Review{By: "bo", Says: adapter.Changes, Commit: head})})
	b.mustTick()
	a.wantState("returned", "bo asked for changes in pull request #1")
	a.wantReviewStep("request another review of pull request #1")
	a.out.Reset()
	a.listen(t.Context(), "main")()
	if out := a.out.String(); !strings.Contains(out, "bo asked for changes") || strings.Contains(out, "run trib land") {
		t.Errorf("review notice: %q", out)
	}
	if err := a.land(); !errors.Is(err, ErrReturned) {
		t.Errorf("err = %v", err)
	}
	b.pulls(adapter.Pull{Branch: "work", Reviews: approved(head)})
	b.mustTick()
	a.wantLanded("work")
}

func TestADraftWaits(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.pulls(adapter.Pull{Branch: "work", Draft: true, Reviews: approved(a.git("rev-parse", "work"))})
	b.mustTick()
	a.wantState("held", "is still a draft")
	a.wantReviewStep("Mark pull request #1 on work ready")
}

func TestWorkCannotCarryAnUnapprovedBranchAlong(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("bottom", "origin/main", "one")
	a.onTop("top", "bottom", "two")
	a.handOver()
	b.pulls(adapter.Pull{Branch: "bottom"})
	b.mustTick()
	a.wantState("held", "it includes bottom, and pull request #1 needs a person's approval")
	b.pulls(adapter.Pull{Branch: "bottom", Reviews: approved(a.git("rev-parse", "bottom"))})
	b.mustTick()
	a.wantLanded("top")
}

func TestAPullRequestHasToGoIntoTheTarget(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("bottom", "origin/main", "one")
	a.onTop("top", "bottom", "two")
	a.handOver()
	bottom := adapter.Pull{Branch: "bottom", Reviews: approved(a.git("rev-parse", "bottom"))}
	top := adapter.Pull{Branch: "top", Into: "bottom", Reviews: approved(a.git("rev-parse", "top"))}
	b.pulls(bottom, top)
	b.mustTick()
	a.wantState("held", "pull request #2 goes into bottom. Change its base to main")
	if on := a.queued().Requests[0].On; on != "bottom" {
		t.Errorf("top is on %q", on)
	}
	top.Into = "main"
	b.pulls(bottom, top)
	b.mustTick()
	a.wantLanded("top")
}

func TestSomeFilesNeedAnApproval(t *testing.T) {
	a, b := withForge(t, "approval: [deploy]\n")
	a.onTop("plain", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.wantLanded("plain")

	a.onTop("guarded", "origin/main", "deploy/start")
	a.handOver()
	b.mustTick()
	a.wantState("held", "it changes deploy/start, which needs a person's approval here. Open a pull request for guarded")
	b.pulls(adapter.Pull{Branch: "guarded", Reviews: approved(a.git("rev-parse", "guarded"))})
	// What was approved doesn't have to be approved again with the work on top of it.
	a.onTop("above", "guarded", "two")
	a.handOver()
	b.mustTick()
	a.wantLanded("plain guarded above")

	// The rule can't be dropped without an approval either.
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "loosen", "origin/main")
	a.write("trib.yaml", strings.Replace(a.git("show", "HEAD:trib.yaml"), "approval: [deploy]", "", 1))
	a.git("commit", "-q", "-m", "loosen")
	a.handOver()
	b.mustTick()
	a.wantState("held", "it changes trib.yaml")
}

func TestAllFilesButSomeNeedAnApproval(t *testing.T) {
	a, b := withForge(t, "approval: [\"!docs\"]\n")
	a.onTop("docs", "origin/main", "docs/one")
	a.handOver()
	b.mustTick()
	a.wantLanded("docs")
	a.onTop("code", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.wantState("held", "it changes one,")
}

// Landing can't be undone, so work waits while it isn't known whether someone wants to
// look at it.
func TestNewWorkWaitsWhileTheForgeIsAway(t *testing.T) {
	a, b := withForge(t, "")
	b.answers("pulls", "gibberish")
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.wantState("held", "because trib can't ask test")
	if q := a.queued(); q.Forge == nil || q.Forge.Error == "" {
		t.Errorf("forge = %+v", q.Forge)
	}
	b.pulls()
	b.mustTick()
	a.wantLanded("work")
}

func TestApprovalNeedsAForge(t *testing.T) {
	_, err := config.Parse([]byte("checks: {a: x}\nstages: [{name: fast, checks: [a]}]\napproval: [deploy]\n"))
	if err == nil || !strings.Contains(err.Error(), "needs an adapter for the forge") {
		t.Errorf("err = %v", err)
	}
}

// The forge doesn't say what a comment is about, so it is about what was on the branch.
func TestACommentApprovesWhatWasThere(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	said := func(at time.Time) []adapter.Review {
		return []adapter.Review{{By: "ann", Says: adapter.Approved, Time: at}}
	}
	b.pulls(adapter.Pull{Branch: "work"})
	b.mustTick()
	comment := time.Now()
	a.write("later", "")
	a.git("commit", "-q", "-m", "later")
	a.git("push", "-q", "origin", "work")
	a.handOver()
	b.pulls(adapter.Pull{Branch: "work", Reviews: said(comment)})
	b.mustTick()
	a.wantState("held", "has changed since ann approved it")
	b.mustTick()
	a.wantState("held", "has changed since ann approved it")

	// trib may not have seen yet what this is about.
	b.pulls(adapter.Pull{Branch: "work", Reviews: said(time.Now().Add(time.Hour))})
	b.mustTick()
	a.wantState("held", "needs a person's approval")

	b.pulls(adapter.Pull{Branch: "work", Reviews: said(time.Now())})
	b.mustTick()
	a.wantLanded("work")
}

func TestACommentCanComeBeforeHandingOver(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	b.pulls(adapter.Pull{Branch: "work"})
	b.mustTick()
	b.pulls(adapter.Pull{Branch: "work", Reviews: []adapter.Review{{By: "ann", Says: adapter.Approved, Time: time.Now()}}})
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
}

func TestSubmittedParentNeedsApprovalBeforeChild(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("base", "origin/main", "one")
	a.onTop("child", "base", "two")
	a.handOver()
	a.handOverBranch("base")
	b.pulls(adapter.Pull{Branch: "base"})
	b.mustTick()
	a.wantLanded("")
	if r := a.queued().Requests; len(r) != 2 || r[0].State != "held" || !strings.Contains(r[0].Why, "approval") || r[1].BlockedBy != "base" {
		t.Fatalf("waiting for review = %+v", r)
	}
	b.pulls(adapter.Pull{Branch: "base", Reviews: approved(a.git("rev-parse", "base"))})
	b.mustTick()
	a.wantLanded("base child")
}

// closes sets which pull request a branch had last, while none is open.
func (f *fixture) closes(p adapter.Pull) {
	f.t.Helper()
	data, err := json.Marshal(adapter.PullsAnswer{Pulls: []adapter.Pull{}, Closed: []adapter.Pull{p}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.answers("pulls", string(data))
}

func TestAClosedPullRequestEndsTheWork(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	head := a.git("rev-parse", "work")
	state := func() string {
		t.Helper()
		b.mustTick()
		q := a.queued()
		if len(q.Branches) != 1 {
			t.Fatalf("branches = %+v", q.Branches)
		}
		if p := q.Branches[0].Pull; p != nil {
			return p.State
		}
		return ""
	}
	b.pulls(adapter.Pull{Branch: "work"})
	if got := state(); got != "review" {
		t.Errorf("open: %q", got)
	}
	last := adapter.Pull{Branch: "work", Head: head, Number: 1, Title: "Work", Ended: time.Now()}
	b.closes(last)
	if got := state(); got != "closed" {
		t.Errorf("closed: %q", got)
	}
	last.Merged = true
	b.closes(last)
	if got := state(); got != "merged" {
		t.Errorf("merged: %q", got)
	}
	b.pulls(adapter.Pull{Branch: "work"})
	if got := state(); got != "review" {
		t.Errorf("open again: %q", got)
	}

	// A new commit brings it back, and as it was merged, that can land like any other work.
	b.closes(last)
	a.write("two", "")
	a.git("commit", "-q", "-m", "add two")
	a.git("push", "-q", "origin", "work")
	if got := state(); got != "" {
		t.Errorf("with a new commit: %q", got)
	}
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
}

func TestPullRequestsAreFollowedWhileChecksRun(t *testing.T) {
	a, b := withForge(t, "")
	release := filepath.Join(t.TempDir(), "go")
	a.git("switch", "-q", "main")
	a.write("trib.yaml", "checks:\n  good: until test -e "+release+"; do sleep 0.05; done\nstages:\n  - name: fast\n    checks: [good]\nadapters:\n  forge: test\n")
	a.git("commit", "-q", "-m", "make the check wait")
	a.git("push", "-q", "origin", "main")
	a.onTop("other", "origin/main", "other")
	other := a.git("rev-parse", "other")
	b.pulls(adapter.Pull{Branch: "other"})
	a.onTop("work", "origin/main", "one")
	a.handOver()
	trib := newTrib(b.repo, b.backend, b.out)
	trib.overtakeEvery = 100 * time.Millisecond
	trib.page = &pageLink{}
	done := make(chan error, 1)
	go func() { done <- tickWith(trib) }()
	pull := func() string {
		for _, o := range a.queued().Branches {
			if o.Name == "other" && o.Pull != nil {
				return o.Pull.State
			}
		}
		return ""
	}
	eventually(t, "it is open", func() bool { return pull() == "review" })
	b.closes(adapter.Pull{Branch: "other", Head: other, Number: 1, Ended: time.Now()})
	trib.page.mu.Lock()
	trib.page.pulls.hear("other")
	trib.page.mu.Unlock()
	eventually(t, "it is closed", func() bool { return pull() == "closed" })
	select {
	case err := <-done:
		t.Fatalf("the check didn't wait: %v", err)
	default:
	}
	os.WriteFile(release, nil, 0o644)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	a.wantLanded("work")
}

func TestClosingAPullRequestStopsTheWork(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	last := adapter.Pull{Branch: "work", Head: a.git("rev-parse", "work"), Number: 1, Ended: time.Now()}
	a.handOver()
	b.closes(last)
	b.mustTick()
	a.wantState("returned", "pull request #1 was closed without merging")
	a.wantReviewStep("Reopen pull request #1")
	if p := a.queued().Requests[0].Pull; p == nil || p.State != "closed" {
		t.Errorf("pull = %+v", p)
	}
	if err := a.land(); !errors.Is(err, ErrReturned) {
		t.Errorf("err = %v", err)
	}

	// Going on with it doesn't get round that.
	a.write("two", "")
	a.git("commit", "-q", "-m", "add two")
	a.handOver()
	b.mustTick()
	a.wantState("returned", "pull request #1 was closed without merging")
	a.wantReviewStep(reviewRequired)
	b.pulls(adapter.Pull{Branch: "work", Reviews: approved(a.git("rev-parse", "work"))})
	b.mustTick()
	a.wantLanded("work")
}

func TestAnotherPullRequestTakesOverClosedWork(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("work", "origin/main", "one")
	last := adapter.Pull{Branch: "work", Head: a.git("rev-parse", "work"), Number: 7, Ended: time.Now()}
	a.onTop("better", "work", "two")
	better := a.git("rev-parse", "better")
	a.handOver()
	b.closes(last)
	b.mustTick()
	a.wantLanded("")
	data, _ := json.Marshal(adapter.PullsAnswer{Closed: []adapter.Pull{last},
		Pulls: []adapter.Pull{{Branch: "better", Into: "main", Number: 8, Reviews: approved(better)}}})
	b.answers("pulls", string(data))
	b.mustTick()
	a.wantLanded("better")
}

func TestClosingAPullRequestWhileChecksRun(t *testing.T) {
	a, b := withForge(t, "")
	started, release := filepath.Join(t.TempDir(), "started"), filepath.Join(t.TempDir(), "go")
	a.git("switch", "-q", "main")
	a.write("trib.yaml", "checks:\n  good: touch "+started+"; until test -e "+release+"; do sleep 0.05; done\nstages:\n  - name: fast\n    checks: [good]\nadapters:\n  forge: test\n")
	a.git("commit", "-q", "-m", "make the check wait")
	a.git("push", "-q", "origin", "main")
	a.onTop("work", "origin/main", "one")
	head := a.git("rev-parse", "work")
	b.pulls(adapter.Pull{Branch: "work", Reviews: approved(head)})
	a.handOver()
	trib := newTrib(b.repo, b.backend, b.out)
	trib.page = &pageLink{}
	done := make(chan error, 1)
	go func() { done <- tickWith(trib) }()
	eventually(t, "the check runs", func() bool { _, err := os.Stat(started); return err == nil })
	b.closes(adapter.Pull{Branch: "work", Head: head, Number: 1, Ended: time.Now()})
	trib.page.mu.Lock()
	trib.page.pulls.hear("work")
	trib.page.mu.Unlock()
	os.WriteFile(release, nil, 0o644)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	a.wantLanded("")
	b.mustTick()
	a.wantState("returned", "pull request #1 was closed without merging")
}
