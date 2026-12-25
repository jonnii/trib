package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/protocol"
)

// quarantining is healing, but the second machine quarantines commits instead.
func quarantining(t *testing.T, config string, files ...string) (a, b *fixture) {
	t.Helper()
	a, b = healing(t, config, files...)
	b.reverts, b.quarantines = false, true
	return a, b
}

func (f *fixture) quarantineOver() bool {
	var rep QueueReport
	f.git("fetch", "-q", "origin", "+"+protocol.Queue+"*:"+protocol.Queue+"*")
	if err := f.repo.readReport(protocol.Queue+"main", &rep); err != nil {
		f.t.Fatal(err)
	}
	return rep.Quarantine != nil && !rep.Quarantine.open()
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
	a, b := quarantining(t, "", "x", "broken", "y")
	onFakeClock(t, func(t *testing.T) {
		culprit, head := a.git("rev-parse", "main~1"), a.remoteMain()
		a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
		a.waiting("one", "one")
		a.waiting("two", "two")
		stop := b.watch()
		eventually(t, "all but the culprit is there", func() bool {
			return a.files() == "one trib.yaml two x y" && b.verified("fast") && a.quarantineOver()
		})
		stop()
		a.git("merge-base", "--is-ancestor", head, "origin/main") // nothing was rewritten
		for _, r := range a.queued().Requests {
			t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
		}
		o := a.see().Outages
		if len(o) != 1 || o[0].Response != "quarantine" || !strings.HasPrefix(o[0].Why, "2 waiting to land, and 3 commits") ||
			o[0].Ended == nil || o[0].Back == "" || len(o[0].Out) != 1 || o[0].Out[0] != culprit {
			t.Errorf("outages = %+v", o)
		}
		if f := a.queued().Quarantine; f == nil || len(f.Out) != 1 || f.Out[0].Title != "add broken" || f.Out[0].Why != "broke good" {
			t.Errorf("quarantine = %+v", f)
		}
		s, err := a.Snapshot(context.Background(), "main")
		if err != nil {
			t.Fatal(err)
		}
		// The history says what was moved, without any reports.
		var quarantined, back []string
		landed := 0
		for _, c := range s.Commits {
			quarantined, back = append(quarantined, c.Quarantined...), append(back, c.Back...)
			if c.Branch == "one" || c.Branch == "two" {
				landed += c.Together
			}
		}
		if len(quarantined) != 3 || len(back) != 2 || !slices.Contains(quarantined, culprit) || slices.Contains(back, culprit) || landed < 2 {
			t.Errorf("quarantined = %v, back = %v, landed %d", quarantined, back, landed)
		}
	}, a, b)
}

func TestSeveralCulpritsAndWhatBuildsOnThemStayOut(t *testing.T) {
	a, b := quarantining(t, twoWays, "broken", "x", "broken2")
	onFakeClock(t, func(t *testing.T) {
		a.write("broken", "built on\n")
		a.git("commit", "-q", "-m", "build on it")
		a.git("push", "-q", "origin", "main")
		a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
		a.waiting("one", "one")
		stop := b.watch()
		eventually(t, "the good ones are back", func() bool { return a.files() == "one trib.yaml x" && a.quarantineOver() })
		stop()
		why := map[string]string{}
		for _, o := range a.queued().Quarantine.Out {
			why[o.Title] = o.Why
		}
		if len(why) != 3 || why["add broken"] != "broke good" || why["add broken2"] != "broke good" || !strings.HasPrefix(why["build on it"], "builds on what stays in quarantine") {
			t.Errorf("kept %v", why)
		}
	}, a, b)
}

func TestNothingIsQuarantinedWithoutWaitingWork(t *testing.T) {
	a, b := quarantining(t, "", "x", "broken")
	onFakeClock(t, func(t *testing.T) {
		main := a.remoteMain()
		stop := b.watch()
		eventually(t, "the culprit shows", func() bool { s := a.see().Searches; return len(s) == 1 && s[0].Culprit != "" })
		if a.remoteMain() != main {
			t.Error("main moved")
		}
		a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
		a.waiting("one", "one") // now there is
		eventually(t, "it lands", func() bool { return a.files() == "one trib.yaml x" && a.quarantineOver() })
		stop()
	}, a, b)
}

func TestARevertIsPreferredWithoutWaitingWork(t *testing.T) {
	a, b := quarantining(t, "", "x", "broken")
	onFakeClock(t, func(t *testing.T) {
		b.reverts = true
		stop := b.watch()
		eventually(t, "main is fixed", func() bool { return a.files() == "trib.yaml x" && b.verified("fast") })
		eventually(t, "the outage ends", func() bool { o := a.see().Outages; return len(o) == 1 && o[0].Ended != nil })
		stop()
		if o := a.see().Outages[0]; o.Response != "revert" || o.Reverted == "" || o.Quarantine != "" {
			t.Errorf("outage = %+v", o)
		}
	}, a, b)
}

func TestAFlukeQuarantinesNothing(t *testing.T) {
	a, b := quarantining(t, "", "x", "y")
	main := a.remoteMain()
	ctx := context.Background()
	ref, _, err := b.sync(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	b.retry.commit = main // but only once
	l := &lander{Trib: b.Trib, branch: "main"}
	if busy, err := l.quarantine(ctx, main, 1); err != nil || !busy {
		t.Fatal(busy, err)
	}
	if now, _ := b.repo.commit(ref); now != main || a.remoteMain() != main {
		t.Error("main moved")
	}
	if !b.searches.tryAgain(main) {
		t.Error("it won't be verified again")
	}
}

// Work that was started from the broken main can need what is in quarantine.
func TestWorkOnTopOfWhatIsQuarantinedWaits(t *testing.T) {
	a, b := quarantining(t, "", "x", "broken")
	onFakeClock(t, func(t *testing.T) {
		a.git("switch", "-q", "-c", "more")
		a.write("x", "more\n")
		a.git("commit", "-q", "-m", "change x")
		a.handOver()
		stop := b.watch()
		eventually(t, "it lands once x is back", func() bool {
			return a.files() == "trib.yaml x" && a.remote("cat-file", "blob", "main:x") == "more" && a.quarantineOver()
		})
		stop()
		if !strings.Contains(b.out.String(), "waits for what is in quarantine") || strings.Contains(b.out.String(), "handed back") {
			t.Errorf("got:\n%s", b.out)
		}
	}, a, b)
}

func TestQuarantineOutlivesTheProcess(t *testing.T) {
	t.Parallel()
	t.Run("reported", func(t *testing.T) { outlives(t, true) })
	t.Run("only in the history", func(t *testing.T) { outlives(t, false) })
}

func outlives(t *testing.T, reported bool) {
	a, b := quarantining(t, "", "x", "broken", "y")
	ctx := context.Background()
	if _, _, err := b.sync(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	b.retry.commit, b.retry.confirmed = a.remoteMain(), true
	l := &lander{Trib: b.Trib, branch: "main"}
	if _, err := l.quarantine(ctx, a.remoteMain(), 1); err != nil {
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
	next.quarantines = true
	stop := next.watch()
	eventually(t, "the rest is back", func() bool { return a.files() == "trib.yaml x y" && a.quarantineOver() })
	stop()
}

func TestMainBreaksAgainBeforeTheQuarantineIsOver(t *testing.T) {
	t.Parallel()
	t.Run("with work waiting", func(t *testing.T) { breaksAgain(t, "one") })
	// Then there is still what has to be put back, and trib can't tell what that is on a
	// broken branch.
	t.Run("with none", func(t *testing.T) { breaksAgain(t) })
}

func breaksAgain(t *testing.T, waiting ...string) {
	a, b := quarantining(t, twoWays, "x", "broken")
	ctx := context.Background()
	if _, _, err := b.sync(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	b.retry.commit, b.retry.confirmed = a.remoteMain(), true
	l := &lander{Trib: b.Trib, branch: "main"}
	if _, err := l.quarantine(ctx, a.remoteMain(), 1); err != nil {
		t.Fatal(err)
	}
	if err := l.publish(ctx); err != nil {
		t.Fatal(err)
	}
	a.git("pull", "-q", "--ff-only", "origin", "main")
	a.pushAll("broken2", "y")
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	for _, branch := range waiting {
		a.waiting(branch, branch)
	}
	files := strings.Join(append(waiting, "trib.yaml x y"), " ")
	stop := b.watch()
	eventually(t, "the good ones are back", func() bool { return a.files() == files && a.quarantineOver() && b.verified("fast") })
	stop()
	if out := a.queued().Quarantine.Out; len(out) != 2 {
		t.Errorf("kept %+v\n%s", out, b.out)
	}
	for _, r := range a.queued().Requests {
		t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
	}
}

func TestWorkThatWasQuarantinedCanBeBroughtBack(t *testing.T) {
	a, b := quarantining(t, "")
	onFakeClock(t, func(t *testing.T) {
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
		eventually(t, "it is quarantined", func() bool { return a.files() == "one trib.yaml" && a.quarantineOver() })
		a.git("switch", "-q", "work")
		err := a.land()
		if err == nil || !strings.Contains(err.Error(), "was quarantined in main") {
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
	}, a, b)
}

// A check that failed from nothing counts for less on the branch, but verifying that again
// would change nothing.
func TestBrokenWorkIsHandedBackAfterACheckFromNothingFailed(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		b.quarantines = true
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(Report{State: "passed", Clean: &CleanCheck{Commit: a.remoteMain(), Failed: []string{"good"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.repo.publish(context.Background(), protocol.Live+"fast", string(data), true); err != nil {
			t.Fatal(err)
		}
		a.work("work", "broken", "")
		a.handOver()
		stop := b.watch()
		defer stop()
		eventually(t, "it is handed back", func() bool {
			q := a.queued().Requests
			return len(q) == 1 && q[0].State == "returned"
		})
	}, a, b)
}

// Once a commit has passed after all, it isn't put in quarantine because the tag couldn't be
// pushed at that moment.
func TestWhatPassedInTheEndIsNotQuarantined(t *testing.T) {
	a, b := twoMachines(t)
	down := filepath.Join(t.TempDir(), "down")
	a.write("trib.yaml", "checks:\n  good: test ! -e "+down+"\nstages:\n  - name: fast\n    checks: [good]\n")
	a.git("commit", "-q", "-m", "needs a service")
	a.git("push", "-q", "origin", "main")
	b.quarantines = true
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	a.write("x", "")
	a.git("commit", "-q", "-m", "add x")
	a.git("push", "-q", "origin", "main")
	if err := os.WriteFile(down, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.run(); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("err = %v, want ErrChecksFailed", err)
	}
	b.searches.wg.Wait()
	os.Remove(down)
	hook := filepath.Join(strings.TrimSpace(a.git("remote", "get-url", "origin")), "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := b.run(); err == nil {
		t.Fatal("the tag was pushed all the same")
	}
	os.Remove(hook)
	a.work("work", "y", "")
	a.handOver()
	if err := tickWith(b.Trib); err != nil {
		t.Fatal(err)
	}
	if out := b.out.String(); strings.Contains(out, "quarantined") {
		t.Errorf("good commits were put in quarantine:\n%s", out)
	}
}

func TestQuarantineRange(t *testing.T) {
	for _, tc := range []struct {
		name, log, base string
		want            []string
	}{
		{"empty", "", "", nil},
		{"first parent", "a\tpass other\t\nb\ta\t", "pass", []string{"a", "b"}},
		{"side branch", "a\tother pass\t", "", nil},
		{"previous quarantine", "a\tpass\t\nb\ta\ta\nc\tb\t", "b", []string{"c"}},
		{"already quarantined", "a\tpass\t\nb\ta\ta", "", nil},
		{"too many", strings.Repeat("a\tpass\t\n", maxQuarantined+1), "", nil},
	} {
		base, suspects, err := quarantineRange("pass", tc.log)
		if err != nil || base != tc.base || !slices.Equal(suspects, tc.want) {
			t.Errorf("%s: got %q %v, %v", tc.name, base, suspects, err)
		}
	}
	if _, _, err := quarantineRange("pass", "commit\t\t"); err == nil {
		t.Error("accepted history without a first parent")
	}
}
