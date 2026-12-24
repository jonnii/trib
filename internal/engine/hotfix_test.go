package engine

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// inAHurry has production on its first commit, and another on main that staging hasn't seen.
// The watcher b runs until the test ends. The checks before production are good and slow.
func inAHurry(t *testing.T) (a, b *fixture, staging, production *host, first, second string) {
	a, b, staging, production, _ = withDeploys(t)
	config := strings.Replace(a.git("show", "HEAD:trib.yaml"), "stages:\n  - name: fast\n    checks: [good]\n",
		"  slow: echo slow >> "+a.log+"; test ! -e bug && test ! -e "+a.log+".down\nstages:\n  - name: fast\n    checks: [good]\n  - name: soak\n    checks: [slow]\n", 1)
	a.write("trib.yaml", config+"\n")
	a.write("code", "one\n")
	a.git("commit", "-q", "-m", "soak it")
	a.git("push", "-q", "origin", "main")
	first = a.git("rev-parse", "main")
	staging.running.Store(first)
	production.running.Store(first)
	b.deploying("deployed")
	stop := b.watch()
	t.Cleanup(stop)
	eventually(t, "production passes", func() bool { return a.shared("confidence/production") == first })
	a.push("other")
	second = a.git("rev-parse", "main")
	return a, b, staging, production, first, second
}

func (f *fixture) hotfix(branch, file, content string, trailers ...string) {
	f.t.Helper()
	if _, _, err := f.StartHotfix(context.Background(), "main", "production", branch); err != nil {
		f.t.Fatal(err)
	}
	f.write(file, content)
	args := []string{"commit", "-q", "-m", "mend " + file}
	for _, tr := range trailers {
		args = append(args, "--trailer", tr)
	}
	f.git(args...)
}

// ship promotes a commit, which production runs as soon as trib deploys it.
func (f *fixture) ship(production *host, from, to string) {
	f.t.Helper()
	c := &fixture{newTrib(f.repo, f.backend, new(bytes.Buffer)), f.t, new(bytes.Buffer), f.log}
	done := make(chan error, 1)
	go func() {
		done <- c.Promote(context.Background(), PromoteOptions{
			Branch: "main", Stage: "production", Commit: to, From: from,
			Wait: WaitOptions{Timeout: 20 * time.Second, Interval: 20 * time.Millisecond},
		})
	}()
	eventually(f.t, "it is under way", func() bool {
		p := f.promoted()
		return p.Commit == to && p.State != "" || len(done) > 0
	})
	production.running.Store(to)
	if err := <-done; err != nil {
		f.t.Fatalf("%v, %s", err, f.promoted())
	}
}

func (f *fixture) landHotfix() error {
	return f.LandHotfix(context.Background(), "main", "production", "", WaitOptions{Timeout: 20 * time.Second, Interval: 20 * time.Millisecond})
}

func (f *fixture) hotfixTip() string { return f.atRemote("refs/heads/" + hotfixBranch("production")) }

func (f *fixture) lineOf() *HotfixLine { return f.stage("production").Environment.Hotfix }

func TestHotfixGoesFromProductionToMain(t *testing.T) {
	a, _, staging, production, first, second := inAHurry(t)
	a.hotfix("fix/one", "mended", "x")
	if on := a.git("merge-base", "HEAD", "main"); on != first {
		t.Fatalf("it started off %s, want %s", short(on), short(first))
	}
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	if files := a.remote("ls-tree", "--name-only", fix); strings.Contains(files, "other") || !strings.Contains(files, "mended") {
		t.Errorf("the hotfix has %q", files)
	}

	// It is what a promotion takes by itself, and brings nothing else.
	if err := a.promote("", ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"from " + short(first) + " to " + short(fix) + " mend mended", "1 change, 1 file", "This is a hotfix, so it hasn't been through staging."} {
		if !strings.Contains(a.out.String(), want) {
			t.Errorf("no %q in:\n%s", want, a.out)
		}
	}
	a.ship(production, first, fix)

	// Main has gone on, and gets it too.
	eventually(t, "main has it", func() bool { l := a.lineOf(); return l != nil && l.Fixes[0].How == "merged" && l.Fixes[0].Live })
	merged := a.remoteMain()
	if ok, _ := a.repo.contains(merged, second); !ok {
		t.Error("main lost something")
	}
	if c := a.git("log", "-1", "--format=%B", merged); !strings.Contains(c, "Trib-Hotfix: "+fix) {
		t.Errorf("main has it as:\n%s", c)
	}
	staging.running.Store(second)
	eventually(t, "staging passes without it", func() bool { return a.shared("confidence/staging") == second })
	if err := a.promote(fix, second); err == nil || !strings.Contains(err.Error(), "it lacks the hotfix "+short(fix)) {
		t.Errorf("err = %v", err)
	}
	// Whoever looks hears of it before what the promotion would bring.
	if e := a.stage("production").Environment; e.Ready != second || !strings.Contains(e.Refused, "it lacks the hotfix "+short(fix)) {
		t.Errorf("status has %+v", e)
	}
	a.out.Reset()
	if err := a.promote("", second); err != nil {
		t.Fatal(err)
	}
	if why, brings := strings.Index(a.out.String(), "it can't be promoted: it lacks the hotfix"), strings.Index(a.out.String(), "it would bring:"); why < 0 || brings < why {
		t.Errorf("it doesn't start with why not:\n%s", a.out)
	}
	staging.running.Store(merged)
	eventually(t, "staging passes with it", func() bool { return a.shared("confidence/staging") == merged })
	if e := a.stage("production").Environment; e.Ready != merged || e.Refused != "" {
		t.Errorf("status has %+v", e)
	}
	a.refuse("refs/trib/promote/asked/*")
	if err := a.promote(fix, merged); err == nil || !strings.Contains(err.Error(), "promote it on trib's page") {
		t.Errorf("err = %v", err)
	}
	a.refuse("nothing")
	a.ship(production, fix, merged)
	eventually(t, "the hotfix branch is gone", func() bool { return a.hotfixTip() == "" })
	if l := a.lineOf(); l != nil {
		t.Errorf("there are hotfixes left: %+v", l)
	}
}

func TestHotfixThatConflictsNeedsAnother(t *testing.T) {
	a, _, staging, production, first, _ := inAHurry(t)
	a.write("code", "two\n")
	a.git("commit", "-q", "-m", "change the code")
	a.git("push", "-q", "origin", "main")
	a.hotfix("fix/code", "code", "one, mended\n")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	a.ship(production, first, fix)
	eventually(t, "it is handed back", func() bool { l := a.lineOf(); return l != nil && l.Merge != nil && l.Merge.State == "returned" })
	if why := a.lineOf().Merge.Why; !strings.Contains(why, "conflicts with main") || !strings.Contains(why, "Trib-Hotfix: "+short(fix)) {
		t.Errorf("why = %s", why)
	}

	a.git("switch", "-q", "main")
	a.work("better", "code", "two, mended\n")
	a.git("commit", "-q", "--amend", "-m", "mend it properly\n\nTrib-Hotfix: "+short(fix))
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	better := a.remoteMain()
	eventually(t, "that takes its place", func() bool { f := a.lineOf().Fixes[0]; return f.How == "matched" && f.In == better })
	if a.lineOf().Merge != nil {
		t.Error("it still waits to be merged")
	}
	if s, err := a.Snapshot(context.Background(), "main"); err != nil || len(s.Commits[0].Hotfixes) != 1 {
		t.Errorf("%v, %+v", err, s.Commits[0])
	}
	staging.running.Store(better)
	eventually(t, "staging passes", func() bool { return a.shared("confidence/staging") == better })
	a.ship(production, fix, better)
}

// Whoever is in a hurry has to know that it isn't their hotfix that is broken.
func TestHotfixWhileTheEnvironmentIsDown(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	if err := os.WriteFile(a.log+".down", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err != ErrReturned || !strings.Contains(a.out.String(), "slow "+brokenAnyway) {
		t.Errorf("err = %v\n%s", err, a.out)
	}
}

// The same, but the person does what trib failed to: merge it.
func TestHotfixMergedByHand(t *testing.T) {
	a, b, _, production, first, _ := inAHurry(t)
	a.write("code", "two\n")
	a.git("commit", "-q", "-m", "change the code")
	a.git("push", "-q", "origin", "main")
	a.hotfix("fix/code", "code", "one, mended\n")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	a.ship(production, first, fix)
	eventually(t, "it is handed back", func() bool { l := a.lineOf(); return l != nil && l.Merge != nil && l.Merge.State == "returned" })
	a.git("switch", "-q", "-c", "by-hand", "main")
	a.git("merge", "-q", "-s", "ours", "-m", "merge the hotfix", fix)
	a.write("code", "two, mended\n")
	a.git("commit", "-q", "--amend", "--no-edit")
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	eventually(t, "main has it", func() bool { return a.lineOf().Fixes[0].How == "merged" })
	if said := b.out.String(); strings.Contains(said, "could not clean up") {
		t.Errorf("the watcher says:\n%s", said)
	}
}

func TestHotfixGetsToMainOnceThatWorks(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	a.push("broken")
	broken := a.git("rev-parse", "main")
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	eventually(t, "it is handed back", func() bool { l := a.lineOf(); return l != nil && l.Merge != nil && l.Merge.State == "returned" })
	if a.remoteMain() != broken {
		t.Fatal("it landed on a broken main")
	}
	a.git("switch", "-q", "main")
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "mend main")
	a.git("push", "-q", "origin", "main")
	eventually(t, "main has it", func() bool { return a.lineOf().Fixes[0].How == "merged" })
}

func TestHotfixSkipsChecks(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	// The bug fails the slow check, which the hotfix has no time for.
	a.hotfix("fix/bug", "bug", "x", "Trib-Skip: slow")
	if err := a.landHotfix(); err == nil || !strings.Contains(err.Error(), "doesn't say why") {
		t.Fatalf("err = %v", err)
	}
	a.git("commit", "-q", "--amend", "-m", "mend bug", "--trailer", "Trib-Skip: slow", "--trailer", "Trib-Skip-Reason: the site is down")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	eventually(t, "the skipped check has run", func() bool {
		f := a.lineOf().Fixes[0]
		return len(f.Checks) == 1 && f.Checks[0].State == "failed" && f.Log != ""
	})
	a.promote("", "")
	if !strings.Contains(a.out.String(), "skipped slow: the site is down; slow failed since") || strings.Contains(a.out.String(), "can't be promoted") {
		t.Errorf("it says:\n%s", a.out)
	}
	// On main, nothing is skipped.
	eventually(t, "main has it", func() bool { return a.lineOf().Fixes[0].In != "" })
	if m := a.git("log", "-1", "--format=%B", a.remoteMain()); strings.Contains(m, "Trib-Skip") {
		t.Errorf("main has:\n%s", m)
	}
	// One that fails a check without saying so doesn't get anywhere.
	a.hotfix("fix/more", "broken", "x")
	if err := a.landHotfix(); err != ErrReturned || a.hotfixTip() != fix {
		t.Errorf("err = %v", err)
	}
}

func TestHotfixLeavesTheRestOut(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	a.work("fix/late", "mended", "x")
	if err := a.landHotfix(); err == nil || !strings.Contains(err.Error(), "it also has 1 commit that landed since") {
		t.Errorf("err = %v", err)
	}
	// Someone can ask without that command.
	a.git("push", "-q", "origin", "fix/late")
	id, err := a.repo.emptyCommit(context.Background(), "HEAD", "late")
	if err != nil {
		t.Fatal(err)
	}
	a.git("push", "-q", "origin", id+":"+protocol.RequestPrefix(hotfixBranch("production"))+"fix/late")
	eventually(t, "it is handed back", func() bool {
		l := a.lineOf()
		return l != nil && len(l.Requests) == 1 && l.Requests[0].State == "returned"
	})
	if a.hotfixTip() != "" {
		t.Error("it landed")
	}
}

// Nobody looks for the commit that older clients asked with, so there has to be an error.
func TestHotfixThatCannotBeAskedFor(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	a.refuse("refs/trib/requests/*|refs/heads/trib/requests/*")
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err == nil || err == ErrWaiting || strings.Contains(a.out.String(), "empty Trib-Land commit") {
		t.Errorf("err = %v\n%s", err, a.out)
	}
}

func TestGoingBackDropsAHotfix(t *testing.T) {
	a, _, _, production, first, _ := inAHurry(t)
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	a.ship(production, first, fix)
	eventually(t, "production passes with it", func() bool { return a.shared("confidence/production") == fix })
	if err := a.promote("", first); err != nil || !strings.Contains(a.out.String(), "would go back from "+short(fix)) || !strings.Contains(a.out.String(), "It takes away the hotfix "+short(fix)) {
		t.Errorf("%v\n%s", err, a.out)
	}
	a.ship(production, fix, first)
	eventually(t, "the hotfix branch is gone", func() bool { return a.hotfixTip() == "" })
}

func TestWhatCountsAsAHotfixOnMain(t *testing.T) {
	f := newFixture(t)
	base := f.git("rev-parse", "main")
	f.git("switch", "-q", "-c", "line")
	f.write("mended", "x")
	f.git("commit", "-q", "-m", "mend it")
	fix := f.git("rev-parse", "HEAD")
	want := func(in, how string) {
		t.Helper()
		if gotIn, got, err := f.repo.mended(fix, base, "main"); err != nil || got != how || gotIn != in {
			t.Errorf("%s in %s, %v; want %s in %s", got, gotIn, err, how, in)
		}
	}
	f.git("switch", "-q", "main")
	f.write("x", "")
	f.git("commit", "-q", "-m", "x")
	want("", "")
	f.git("merge", "-q", "--no-ff", "-m", "merge it", "line")
	merge := f.git("rev-parse", "main")
	want(merge, "merged")
	f.git("revert", "-m", "1", "--no-edit", merge)
	want("", "")
	f.write("y", "")
	f.git("commit", "-q", "-m", "mend it again\n\nTrib-Hotfix: "+short(fix)+"\n\nand more")
	again := f.git("rev-parse", "main")
	want(again, "matched")
	f.git("commit", "-q", "--allow-empty", "-m", "Set aside\n\nTrib-Quarantined: "+again)
	want("", "")
	f.git("commit", "-q", "--allow-empty", "-m", "Put back\n\nTrib-Put-Back: "+again)
	want(again, "matched")
}
