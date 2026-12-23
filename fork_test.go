package main

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// forking is healing, but the second machine sets commits aside instead.
func forking(t *testing.T, config string, files ...string) (a, b *fixture) {
	t.Helper()
	a, b = healing(t, config, files...)
	b.reverts, b.forks = false, true
	return a, b
}

func (f *fixture) forkOver() bool {
	var rep QueueReport
	f.git("fetch", "-q", "origin", "+"+queueRefs+"*:"+queueRefs+"*")
	if err := f.repo.readReport(queueRefs+"main", &rep); err != nil {
		f.t.Fatal(err)
	}
	return rep.Fork != nil && !rep.Fork.open()
}

// waiting hands over work that was started before main broke.
func (f *fixture) waiting(branch, file string) {
	f.t.Helper()
	f.git("switch", "-q", "-c", branch, "confidence/fast")
	f.write(file, file+"\n")
	f.git("commit", "-q", "-m", "add "+file)
	f.handOver()
}

func TestWorkLandsWhileMainIsBroken(t *testing.T) {
	a, b := forking(t, "", "x", "broken", "y")
	culprit, head := a.git("rev-parse", "main~1"), a.remoteMain()
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	a.waiting("one", "one")
	a.waiting("two", "two")
	stop := b.watch()
	eventually(t, "all but the culprit is there", func() bool {
		return a.files() == "one trib.yaml two x y" && b.verified("fast") && a.forkOver()
	})
	stop()
	a.git("merge-base", "--is-ancestor", head, "origin/main") // nothing was rewritten
	for _, r := range a.queued().Requests {
		t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
	}
	o := a.see().Outages
	if len(o) != 1 || o[0].Response != "fork" || !strings.HasPrefix(o[0].Why, "2 waiting to land, and 3 commits") ||
		o[0].Ended == nil || o[0].Back == "" || len(o[0].Out) != 1 || o[0].Out[0] != culprit {
		t.Errorf("outages = %+v", o)
	}
	if f := a.queued().Fork; f == nil || len(f.Out) != 1 || f.Out[0].Title != "add broken" || f.Out[0].Why != "broke good" {
		t.Errorf("fork = %+v", f)
	}
	s, err := a.Snapshot(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	// The history says what was moved, without any reports.
	var aside, back []string
	landed := 0
	for _, c := range s.Commits {
		aside, back = append(aside, c.Aside...), append(back, c.Back...)
		if c.Branch == "one" || c.Branch == "two" {
			landed += c.Together
		}
	}
	if len(aside) != 3 || len(back) != 2 || !slices.Contains(aside, culprit) || slices.Contains(back, culprit) || landed < 2 {
		t.Errorf("aside = %v, back = %v, landed %d", aside, back, landed)
	}
}

func TestSeveralCulpritsAndWhatBuildsOnThemStayOut(t *testing.T) {
	a, b := forking(t, twoWays, "broken", "x", "broken2")
	a.write("broken", "built on\n")
	a.git("commit", "-q", "-m", "build on it")
	a.git("push", "-q", "origin", "main")
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	a.waiting("one", "one")
	stop := b.watch()
	eventually(t, "the good ones are back", func() bool { return a.files() == "one trib.yaml x" && a.forkOver() })
	stop()
	why := map[string]string{}
	for _, o := range a.queued().Fork.Out {
		why[o.Title] = o.Why
	}
	if len(why) != 3 || why["add broken"] != "broke good" || why["add broken2"] != "broke good" || !strings.HasPrefix(why["build on it"], "builds on what was left out") {
		t.Errorf("left out %v", why)
	}
}

func TestNothingIsSetAsideWithoutWaitingWork(t *testing.T) {
	a, b := forking(t, "", "x", "broken")
	main := a.remoteMain()
	stop := b.watch()
	eventually(t, "the culprit shows", func() bool { s := a.see().Searches; return len(s) == 1 && s[0].Culprit != "" })
	if a.remoteMain() != main {
		t.Error("main moved")
	}
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	a.waiting("one", "one") // now there is
	eventually(t, "it lands", func() bool { return a.files() == "one trib.yaml x" && a.forkOver() })
	stop()
}

func TestARevertIsPreferredWithoutWaitingWork(t *testing.T) {
	a, b := forking(t, "", "x", "broken")
	b.reverts = true
	stop := b.watch()
	eventually(t, "main is fixed", func() bool { return a.files() == "trib.yaml x" && b.verified("fast") })
	eventually(t, "the outage ends", func() bool { o := a.see().Outages; return len(o) == 1 && o[0].Ended != nil })
	stop()
	if o := a.see().Outages[0]; o.Response != "revert" || o.Reverted == "" || o.Aside != "" {
		t.Errorf("outage = %+v", o)
	}
}

func TestAFlukeSetsNothingAside(t *testing.T) {
	a, b := forking(t, "", "x", "y")
	main := a.remoteMain()
	ctx := context.Background()
	ref, _, err := b.sync(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	b.failed = main // but only once
	l := &lander{Trib: b.Trib, branch: "main"}
	if busy, err := l.fork(ctx, main, 1); err != nil || !busy {
		t.Fatal(busy, err)
	}
	if now, _ := b.repo.commit(ref); now != main || a.remoteMain() != main {
		t.Error("main moved")
	}
	if !b.searches.tryAgain(main) {
		t.Error("it won't be verified again")
	}
}

// Work that was started from the broken main can need what is set aside.
func TestWorkOnTopOfWhatIsSetAsideWaits(t *testing.T) {
	a, b := forking(t, "", "x", "broken")
	a.git("switch", "-q", "-c", "more")
	a.write("x", "more\n")
	a.git("commit", "-q", "-m", "change x")
	a.handOver()
	stop := b.watch()
	eventually(t, "it lands once x is back", func() bool {
		return a.files() == "trib.yaml x" && a.git("show", "origin/main:x") == "more" && a.forkOver()
	})
	stop()
	if !strings.Contains(b.out.String(), "waits for what was set aside") || strings.Contains(b.out.String(), "handed back") {
		t.Errorf("got:\n%s", b.out)
	}
}

func TestForkOutlivesTheProcess(t *testing.T) {
	t.Run("reported", func(t *testing.T) { outlives(t, true) })
	t.Run("only in the history", func(t *testing.T) { outlives(t, false) })
}

func outlives(t *testing.T, reported bool) {
	a, b := forking(t, "", "x", "broken", "y")
	ctx := context.Background()
	if _, _, err := b.sync(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	b.failed, b.sure = a.remoteMain(), true
	l := &lander{Trib: b.Trib, branch: "main"}
	if _, err := l.fork(ctx, a.remoteMain(), 1); err != nil {
		t.Fatal(err)
	}
	if reported {
		if err := l.publish(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.files(); got != "trib.yaml" {
		t.Fatalf("files = %s", got)
	}
	next := &fixture{newTrib(b.repo, b.backend, b.out), t, b.out, b.log}
	next.forks = true
	stop := next.watch()
	eventually(t, "the rest is back", func() bool { return a.files() == "trib.yaml x y" && a.forkOver() })
	stop()
}

func TestMainBreaksAgainBeforeTheForkIsOver(t *testing.T) {
	a, b := forking(t, twoWays, "x", "broken")
	ctx := context.Background()
	if _, _, err := b.sync(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	b.failed, b.sure = a.remoteMain(), true
	l := &lander{Trib: b.Trib, branch: "main"}
	if _, err := l.fork(ctx, a.remoteMain(), 1); err != nil {
		t.Fatal(err)
	}
	if err := l.publish(ctx); err != nil {
		t.Fatal(err)
	}
	a.git("pull", "-q", "--ff-only", "origin", "main")
	a.pushAll("broken2", "y")
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	a.waiting("one", "one")
	stop := b.watch()
	eventually(t, "the good ones are back", func() bool { return a.files() == "one trib.yaml x y" && a.forkOver() && b.verified("fast") })
	stop()
	if out := a.queued().Fork.Out; len(out) != 2 {
		t.Errorf("left out %+v\n%s", out, b.out)
	}
	for _, r := range a.queued().Requests {
		t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
	}
}

func TestWorkThatWasSetAsideCanBeBroughtBack(t *testing.T) {
	a, b := forking(t, "")
	a.work("work", "broken", "")
	a.write("kept", "")
	a.git("commit", "-q", "-m", "and more")
	// It gets past the queue, as if by hand.
	a.git("switch", "-q", "main")
	a.git("merge", "-q", "--no-ff", "-m", "merge work", "work")
	a.git("push", "-q", "origin", "main")
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	a.waiting("one", "one")
	stop := b.watch()
	defer stop()
	eventually(t, "it is set aside", func() bool { return a.files() == "one trib.yaml" && a.forkOver() })
	a.git("switch", "-q", "work")
	err := a.land()
	if err == nil || !strings.Contains(err.Error(), "was set aside in main") {
		t.Fatalf("err = %v", err)
	}
	_, command, _ := strings.Cut(err.Error(), "&& git cherry-pick -x -m 1 ")
	commit, _, _ := strings.Cut(command, "\n")
	a.git("merge", "-q", "--no-edit", "origin/main")
	a.git("cherry-pick", "-m", "1", commit)
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "fix it")
	if err := a.land(); err != nil {
		t.Fatal(err)
	}
	if got := a.files(); got != "kept one trib.yaml" {
		t.Errorf("files = %s", got)
	}
}
