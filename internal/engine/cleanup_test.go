package engine

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

// later deletes landed branches as if some time had passed, and returns what is left.
func (f *fixture) later(after time.Duration) string {
	f.t.Helper()
	return f.laterWith(&lander{Trib: newTrib(f.repo, f.backend, f.out), branch: "main"}, after)
}

func (f *fixture) laterWith(l *lander, after time.Duration) string {
	f.t.Helper()
	ref, _, err := f.sync(context.Background(), "main")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := l.deleteLanded(context.Background(), ref, time.Now().Add(after)); err != nil {
		f.t.Fatal(err)
	}
	return f.branchesThere()
}

func (f *fixture) branchesThere() string {
	f.t.Helper()
	names := strings.Fields(f.remote("for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads"))
	return strings.Join(slices.DeleteFunc(names, func(name string) bool { return name == "main" }), " ")
}

func (f *fixture) wantLeft(got, want string) {
	f.t.Helper()
	if got != want {
		f.t.Fatalf("branches left: %q, want %q\n%s", got, want, f.out)
	}
}

func TestLandedBranchesGoAfterAnHour(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	a.handOver()
	a.onTop("other", "origin/main", "two")
	b.mustTick()
	a.wantLanded("work")

	b.wantLeft(b.later(50*time.Minute), "other work")
	b.wantLeft(b.later(61*time.Minute), "other")
	if out := b.out.String(); !strings.Contains(out, "deleted a branch that landed: work\n  work was at "+a.git("rev-parse", "work")) {
		t.Errorf("got:\n%s", out)
	}
	b.wantLeft(b.later(100*24*time.Hour), "other")
}

func TestCleanupIsUpToTheProject(t *testing.T) {
	for setting, want := range map[string]string{"never": "work", "2h": "work", "30m": ""} {
		t.Run(setting, func(t *testing.T) {
			a, b := twoMachines(t)
			a.write("trib.yaml", a.git("show", "HEAD:trib.yaml")+"\ncleanup: "+setting+"\n")
			a.git("commit", "-q", "-m", "say how long branches stay")
			a.git("push", "-q", "origin", "main")
			a.onTop("work", "origin/main", "one")
			a.handOver()
			b.mustTick()
			a.wantLanded("work")
			b.wantLeft(b.later(61*time.Minute), want)
		})
	}
}

// To git, a branch without commits of its own is merged, wherever it starts.
func TestABranchThatWasJustMadeStays(t *testing.T) {
	a, b := twoMachines(t)
	a.git("push", "-q", "origin", "main:refs/heads/before")
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
	a.git("push", "-q", "origin", "work:refs/heads/from-work")
	a.git("fetch", "-q", "origin")
	a.git("push", "-q", "origin", "origin/main:refs/heads/from-main")
	b.wantLeft(b.later(61*time.Minute), "before from-main from-work")

	// The same goes for the branch itself once it is used for something else.
	a.git("push", "-q", "origin", "origin/main:refs/heads/work")
	b.wantLeft(b.later(61*time.Minute), "before from-main from-work work")
}

func TestABranchCanBeUsedAgainAfterItIsGone(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	b.wantLeft(b.later(61*time.Minute), "")

	// a still thinks that the remote has it.
	a.write("two", "")
	a.git("commit", "-q", "-m", "add two")
	a.git("push", "-q", "origin", "work")
	a.handOver()
	b.mustTick()
	a.wantLanded("work work")
	b.wantLeft(b.later(61*time.Minute), "")

	a.write("three", "")
	a.git("commit", "-q", "-m", "add three")
	a.handOver() // without a push
	b.mustTick()
	a.wantLanded("work work work")
	b.wantLeft(b.later(61*time.Minute), "")

	if err := a.Start(context.Background(), "main", "Add four"); err != nil {
		t.Fatal(err)
	}
	b.wantLeft(b.later(61*time.Minute), "work")
}

func TestAPushWinsOverCleanup(t *testing.T) {
	a, b := twoMachines(t)
	for _, name := range []string{"one", "two"} {
		a.onTop(name, "origin/main", name)
		a.handOver()
	}
	b.mustTick()
	b.mustTick()
	l := &lander{Trib: newTrib(b.repo, b.backend, b.out), branch: "main"}
	b.git("fetch", "-q", "origin", "+refs/heads/*:"+protocol.Branches+"*")
	was := a.git("rev-parse", "one")
	a.git("switch", "-q", "one")
	a.write("more", "")
	a.git("commit", "-q", "-m", "more")
	a.git("push", "-q", "origin", "one")
	if err := l.deleteBranches(context.Background(), []LandedBranch{{Branch: "one", Commit: was}, {Branch: "two", Commit: a.git("rev-parse", "two")}}); err != nil {
		t.Fatal(err)
	}
	b.wantLeft(b.branchesThere(), "one")
}

func TestBranchesThatOthersNeedStay(t *testing.T) {
	a, b := withForge(t, "")
	a.onTop("bottom", "origin/main", "one")
	a.handOver()
	a.onTop("top", "bottom", "two")
	a.onTop("base", "origin/main", "three")
	a.handOver()
	a.onTop("reviewed", "origin/main", "four")
	a.handOver()
	for range 3 {
		b.mustTick()
	}
	b.pulls(adapter.Pull{Branch: "top", Into: "base"}, adapter.Pull{Branch: "reviewed", Into: "release"})
	b.wantLeft(b.later(61*time.Minute), "base bottom reviewed top")
	b.pulls()
	b.wantLeft(b.later(61*time.Minute), "bottom top")
	a.handOverBranch("top")
	b.mustTick()

	b.answers("pulls", "{}") // that isn't an answer, so nothing is safe to delete
	ref, _, err := b.sync(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	l := &lander{Trib: newTrib(b.repo, b.backend, b.out), branch: "main"}
	if err := l.deleteLanded(context.Background(), ref, time.Now().Add(61*time.Minute)); err == nil {
		t.Error("went on without an answer about pull requests")
	}
	b.wantLeft(b.branchesThere(), "bottom top")
	b.pulls()
	b.wantLeft(b.later(61*time.Minute), "")
}

// A branch can land with another on top of it, without having been handed over.
func TestAStackGoesWithItsTop(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		a.onTop("bottom", "origin/main", "one")
		pushed := func(branch string) bool {
			a.git("fetch", "-q", "origin", "+refs/trib/events/*:refs/trib/events/*")
			events, err := newTrib(a.repo, a.backend, a.out).Events("main")
			return err == nil && slices.ContainsFunc(events, func(e Event) bool { return e.Kind == WorkPushed && e.Branch == branch })
		}
		eventually(t, "there is an event about it", func() bool { return pushed("bottom") })
		a.onTop("top", "bottom", "two")
		if err := a.land(); err != nil {
			t.Fatal(err)
		}
		stop()
		b.wantLeft(b.later(61*time.Minute), "")
	}, a, b)
}

func TestABranchWhoseWorkWasTakenOutStays(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "--detach", "origin/main")
	landed := a.git("rev-parse", "HEAD")
	a.git("revert", "-m", "1", "--no-commit", landed)
	a.git("commit", "-q", "-m", "Revert it\n\n"+revertTrailer+": "+landed)
	a.git("push", "-q", "origin", "HEAD:main")
	b.wantLeft(b.later(61*time.Minute), "work")
}

func TestManyBranchesGoALittleAtATime(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	tip := a.git("rev-parse", "work")
	a.git("fetch", "-q", "origin")
	// Landings that name other branches come to the same as landing each.
	commit := a.git("rev-parse", b.remoteMain())
	var refs []string
	for i := range maxCleanup + 5 {
		name := "old" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		commit = a.git("commit-tree", commit+"^{tree}", "-p", commit, "-p", tip, "-m", "Land "+name+"\n\n"+landedTrailer+": "+name+" request="+tip+" waited=1s")
		refs = append(refs, tip+":refs/heads/"+name)
	}
	a.git(append([]string{"push", "-q", "origin", commit + ":refs/heads/main"}, refs...)...)
	recorder := newRecorder(b.repo, "main")
	l := &lander{Trib: newTrib(b.repo, b.backend, b.out), branch: "main"}
	l.events = recorder
	if left := strings.Fields(b.laterWith(l, 61*time.Minute)); len(left) != 6 {
		t.Fatalf("%d left: %v", len(left), left)
	}
	b.wantLeft(b.laterWith(l, 61*time.Minute), "")
	if len(recorder.pending) != 2 || len(recorder.pending[0].Branches) != maxCleanup || len(recorder.pending[0].Commits) != maxCleanup {
		t.Fatalf("events = %+v", recorder.pending)
	}
	if got, want := recorder.pending[0].String(), "deleted 50 branches that landed: oldaa, oldab and 48 more"; got != want {
		t.Errorf("said %q, want %q", got, want)
	}
}

func TestAProtectedBranchIsOnlyTriedOnce(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.remote("config", "receive.denyDeletes", "true")
	l := &lander{Trib: newTrib(b.repo, b.backend, b.out), branch: "main"}
	ref, _, err := b.sync(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.deleteLanded(context.Background(), ref, time.Now().Add(time.Hour*2)); err == nil || !strings.Contains(err.Error(), "work: [remote rejected]") {
		t.Errorf("err = %v", err)
	}
	b.wantLeft(b.laterWith(l, 2*time.Hour), "work") // without trying, or this fails
}

func TestCleanupSetting(t *testing.T) {
	for text, want := range map[string]time.Duration{"": time.Hour, "cleanup: 90m": 90 * time.Minute, "cleanup: 7d": 7 * 24 * time.Hour, "cleanup: never": 0, "cleanup: false": 0, "cleanup: off": 0,
		"cleanup: 0": -1, "cleanup: -1h": -1, "cleanup: soon": -1, "cleanup: 0d": -1, "cleanup: 5": -1} {
		c, err := config.Parse([]byte("checks: {a: b}\nstages: [{name: x, checks: [a]}]\n" + text))
		if (err != nil) != (want < 0) {
			t.Errorf("%s: err = %v", text, err)
		}
		if err != nil {
			continue
		}
		if after, on := c.CleanupAfter(); after != want || on != (want > 0) {
			t.Errorf("%s: %v, %v", text, after, on)
		}
	}
}

func TestPreviewCleanup(t *testing.T) {
	a, b := withForge(t, "cleanup: 2h\n")
	a.onTop("work", "origin/main", "one")
	a.handOver()
	a.onTop("reviewed", "origin/main", "two")
	a.handOver()
	b.mustTick()
	b.mustTick()
	a.git("fetch", "-q", "origin")
	a.git("push", "-q", "origin", "origin/main:refs/heads/fresh", "work:refs/heads/copy")
	b.pulls(adapter.Pull{Branch: "reviewed", Into: "release"})
	look := func() (*CleanupPreview, map[string]string) {
		t.Helper()
		p, err := b.PreviewCleanup(context.Background(), "main")
		if err != nil {
			t.Fatal(err)
		}
		kept := map[string]string{}
		for _, branch := range p.Branches {
			if kept[branch.Branch] = branch.Kept; (branch.Kept == "") != (branch.Due != nil) {
				t.Errorf("%+v is due and stays", branch)
			}
		}
		return p, kept
	}
	p, kept := look()
	if want := map[string]string{"work": "", "reviewed": keptPull, "fresh": keptNew, "copy": keptOthers}; !maps.Equal(kept, want) || p.Off || p.Problem != "" {
		t.Errorf("preview = %+v", p)
	}
	for _, branch := range p.Branches {
		if left := time.Until(*cmp.Or(branch.Due, new(time.Time))); branch.Branch == "work" && (left < 110*time.Minute || left > 2*time.Hour) {
			t.Errorf("work is due in %s", left)
		}
	}
	b.wantLeft(b.branchesThere(), "copy fresh reviewed work")

	b.answers("pulls", "{}")
	if p, kept := look(); p.Problem == "" || kept["work"] != "" {
		t.Errorf("without an answer about pull requests: %+v", p)
	}
}
