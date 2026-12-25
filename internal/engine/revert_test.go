package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// healing returns two machines, with everything on main verified and the second
// one ready to revert what breaks it. files are pushed at once, one commit each.
func healing(t *testing.T, config string, files ...string) (a, b *fixture) {
	t.Helper()
	a, b = twoMachines(t)
	b.reverts = true
	if config != "" {
		a.write("trib.yaml", strings.ReplaceAll(config, "LOG", a.log))
		a.git("commit", "-q", "-m", "config")
		a.git("push", "-q", "origin", "main")
	}
	stop := b.watch()
	eventually(t, "main is verified", func() bool { return b.verified("fast") })
	stop()
	a.pushAll(files...)
	return a, b
}

func (f *fixture) pushAll(files ...string) {
	f.t.Helper()
	for _, file := range files {
		f.write(file, file+"\n")
		f.git("commit", "-q", "-m", "add "+file)
	}
	f.git("push", "-q", "origin", "main")
}

// verified says whether a stage's tag is at the remote's newest commit.
func (f *fixture) verified(stage string) bool {
	return f.shared("confidence/"+stage) == f.remoteMain()
}

// files lists what is on the remote's main.
func (f *fixture) files() string {
	return strings.ReplaceAll(f.remote("ls-tree", "--name-only", "main"), "\n", " ")
}

func TestCulpritIsReverted(t *testing.T) {
	a, b := healing(t, "", "x", "broken", "y")
	onFakeClock(t, func(t *testing.T) {
		culprit := a.git("rev-parse", "main~1")
		stop := b.watch()
		eventually(t, "main is fixed", func() bool { return a.files() == "trib.yaml x y" && b.verified("fast") })
		eventually(t, "the outage ends", func() bool { o := a.see().Outages; return len(o) == 1 && o[0].Ended != nil })
		stop()
		landed := a.remoteMain()
		s := a.see()
		if len(s.Outages) != 1 {
			t.Fatalf("outages = %+v", s.Outages)
		}
		o := s.Outages[0]
		if o.Commit != a.git("rev-parse", "main") || o.Culprit != culprit || o.Reverted != landed || o.Fixed != landed || len(o.Checks) != 1 {
			t.Errorf("outage = %+v", o)
		}
		if len(s.Searches) != 0 {
			t.Errorf("searches = %+v", s.Searches)
		}
		if q := a.queued(); len(q.Landed) != 1 || q.Landed[0].Title != `Revert "add broken"` {
			t.Errorf("landed = %+v", q.Landed)
		}
		// The first commit, the batch with and without kept files, two to search it, two
		// to be sure, one without the culprit, and one on the last verified commit to rule out
		// the environment. Landing and verifying that take no more.
		if a.runs() != 9 {
			t.Errorf("ran the check %d times, want 9:\n%s", a.runs(), b.out)
		}
	}, a, b)
}

func TestOneCommitIsRevertedToo(t *testing.T) {
	a, b := healing(t, "", "broken")
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "main is fixed", func() bool { return a.files() == "trib.yaml" && b.verified("fast") })
		stop()
	}, a, b)
}

func TestNothingIsRevertedUnasked(t *testing.T) {
	a, b := healing(t, "", "x", "broken")
	b.reverts = false
	main := a.remoteMain()
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "the culprit shows", func() bool { s := a.see().Searches; return len(s) == 1 && s[0].Culprit != "" })
		time.Sleep(200 * time.Millisecond)
		stop()
		if searches := a.see().Searches; a.remoteMain() != main || len(searches) != 1 || searches[0].Fix != "" {
			t.Error("reverted it anyway")
		}
	}, a, b)
}

// givesUp waits for b to say why it won't revert something, and makes sure that
// it stays with that.
func givesUp(t *testing.T, a, b *fixture, why string) {
	t.Helper()
	onFakeClock(t, func(t *testing.T) {
		main := a.remoteMain()
		stop := b.watch()
		eventually(t, "it gives up", func() bool { s := a.see().Searches; return len(s) == 1 && strings.HasPrefix(s[0].Fix, "not reverted") })
		runs := a.runs()
		time.Sleep(300 * time.Millisecond)
		stop()
		s := a.see()
		if len(s.Searches) != 1 {
			t.Fatalf("searches = %+v", s.Searches)
		}
		if !strings.Contains(s.Searches[0].Fix, why) {
			t.Errorf("fix = %q, want %q", s.Searches[0].Fix, why)
		}
		if a.runs() != runs {
			t.Error("kept trying")
		}
		if a.remoteMain() != main {
			t.Error("main moved")
		}
		if len(s.Outages) != 1 || s.Outages[0].Ended != nil {
			t.Errorf("outages = %+v", s.Outages)
		}
	}, a, b)
}

func TestConflictingRevertIsLeftToPeople(t *testing.T) {
	a, b := healing(t, "", "broken")
	a.write("broken", "changed since\n")
	a.git("commit", "-q", "-m", "build on it")
	a.git("push", "-q", "origin", "main")
	givesUp(t, a, b, "conflicts with main at "+short(a.remoteMain())+" in broken")
}

const twoWays = `checks:
  good: echo ran >> LOG; test ! -e broken && test ! -e broken2
stages:
  - name: fast
    checks: [good]
`

func TestRevertThatDoesNotHelpIsNotLanded(t *testing.T) {
	a, b := healing(t, twoWays, "broken", "x", "broken2")
	givesUp(t, a, b, "fails without it too")
}

func TestRevertIsNotReverted(t *testing.T) {
	a, b := healing(t, "")
	a.write("broken", "")
	a.git("commit", "-q", "-m", "Revert something", "-m", revertTrailer+": "+a.git("rev-parse", "main"))
	a.git("push", "-q", "origin", "main")
	givesUp(t, a, b, "itself a revert that trib made")
}

func TestTwoChecksBrokenByDifferentCommits(t *testing.T) {
	a, b := healing(t, `checks:
  one: test ! -e broken
  two: test ! -e broken2
stages:
  - name: fast
    checks: [one, two]
`, "broken", "x", "broken2")
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "both are reverted", func() bool { return a.files() == "trib.yaml x" && b.verified("fast") })
		eventually(t, "the outage ends", func() bool { o := a.see().Outages; return len(o) == 1 && o[0].Ended != nil })
		stop()
	}, a, b)
}

const slowStage = `checks:
  good: test ! -e bad
  slow: echo ran >> LOG; test ! -e broken
stages:
  - name: fast
    checks: [good]
  - name: slow
    checks: [slow]
`

func TestLaterStageRevertsOnMain(t *testing.T) {
	a, b := healing(t, slowStage)
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "slow is verified", func() bool { return b.verified("slow") })
		a.pushAll("broken", "x")
		eventually(t, "slow is fixed", func() bool { return a.files() == "trib.yaml x" && b.verified("slow") })
		eventually(t, "the outage ends", func() bool { o := a.stage("slow").Outages; return len(o) == 1 && o[0].Ended != nil })
		stop()
		if o := a.see().Outages; len(o) != 0 {
			t.Errorf("fast was never broken: %+v", o)
		}
	}, a, b)
}

// A process that starts between a revert landing and the stage getting to it
// finds the same culprit again.
func TestCulpritIsRevertedOnce(t *testing.T) {
	a, b := healing(t, "", "broken")
	ctx := context.Background()
	target := a.remoteMain()
	check := plannedCheck{name: "good", Run: "test ! -e broken"}
	b.git("fetch", "-q", "origin")
	r, why, err := b.undo(ctx, "main", target, target, check)
	if err != nil || why != "" || r.landed != "" {
		t.Fatal(r, why, err)
	}
	b.git("switch", "-q", "--detach", "origin/main")
	b.git("merge", "-q", "--no-ff", "-m", "land it", "-m", revertTrailer+": "+target, r.commit)
	b.git("push", "-q", "origin", "HEAD:main")
	landed := b.git("rev-parse", "HEAD")
	if r, why, err = b.undo(ctx, "main", target, target, check); err != nil || why != "" || r.landed != landed {
		t.Errorf("before the stage gets to it: %+v, %q, %v", r, why, err)
	}
	if _, why, err = b.undo(ctx, "main", landed, target, check); err != nil || !strings.Contains(why, "did that already") {
		t.Errorf("after: %q, %v", why, err)
	}
}

func TestRevertedWorkCanBeBroughtBack(t *testing.T) {
	a, b := healing(t, slowStage)
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		defer stop()
		eventually(t, "slow is verified", func() bool { return b.verified("slow") })
		a.work("work", "broken", "")
		a.write("kept", "")
		a.git("commit", "-q", "-m", "and more")
		if err := a.land(); err != nil {
			t.Fatal(err)
		}
		a.work("other", "other", "") // starts from main while that is broken
		eventually(t, "the work is reverted", func() bool { return a.files() == "trib.yaml" && b.verified("slow") })
		if err := a.land(); err != nil {
			t.Errorf("other work: %v", err)
		}
		a.git("switch", "-q", "work")
		err := a.land()
		if err == nil || !strings.Contains(err.Error(), "was reverted in") {
			t.Fatalf("err = %v", err)
		}
		_, command, _ := strings.Cut(err.Error(), "&& git revert ")
		commit, _, _ := strings.Cut(command, "\n")
		a.git("merge", "-q", "--no-edit", "origin/main")
		a.git("revert", "--no-edit", commit)
		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "fix it")
		if err := a.land(); err != nil {
			t.Fatal(err)
		}
		if got := a.files(); got != "kept other trib.yaml" {
			t.Errorf("files = %s", got)
		}
	}, a, b)
}

func TestFlukeIsVerifiedAgain(t *testing.T) {
	a, b := healing(t, "checks:\n  good: echo ran >> LOG; test $(wc -l < LOG) -ne 2\nstages:\n  - name: fast\n    checks: [good]\n")
	onFakeClock(t, func(t *testing.T) {
		b.clean = true // or the failure would be put down to kept files right away
		runs := a.runs()
		if runs != 1 {
			t.Fatalf("ran the check %d times, want 1", runs)
		}
		a.pushAll("x")
		main := a.remoteMain()
		stop := b.watch()
		eventually(t, "it passes", func() bool { return b.verified("fast") })
		eventually(t, "the outage ends", func() bool { o := a.see().Outages; return len(o) == 1 && o[0].Ended != nil })
		stop()
		if o := a.see().Outages[0]; a.remoteMain() != main || o.Resolution() != "passed when tried again" {
			t.Errorf("outage = %+v", o)
		}
	}, a, b)
}

func TestOutageOutlivesTheProcessAndEndsWithAnyFix(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	a.push("broken")
	first := a.remoteMain()
	for range 2 {
		if err := newTrib(b.repo, b.backend, b.out).Run(context.Background(), "main", ""); !errors.Is(err, ErrChecksFailed) {
			t.Fatal(err)
		}
	}
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "fix")
	a.git("push", "-q", "origin", "main")
	if err := newTrib(b.repo, b.backend, b.out).Run(context.Background(), "main", ""); err != nil {
		t.Fatal(err)
	}
	if o := a.see().Outages; len(o) != 1 || o[0].Commit != first || o[0].Fixed != a.remoteMain() || o[0].Ended == nil || !strings.HasPrefix(o[0].Resolution(), "fixed by") {
		t.Errorf("outages = %+v", o)
	}
}
