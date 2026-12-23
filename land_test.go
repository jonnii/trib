package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// land hands over f's branch and waits for the answer.
func (f *fixture) land() error {
	return f.Land(context.Background(), "main", "", true, 20*time.Millisecond)
}

// handOver is land without the waiting.
func (f *fixture) handOver() {
	f.t.Helper()
	if err := f.Land(context.Background(), "main", "", false, 0); err != nil {
		f.t.Fatal(err)
	}
}

// work commits a file on a new branch off the remote's main.
func (f *fixture) work(branch, file, content string) {
	f.t.Helper()
	f.git("fetch", "-q", "origin")
	f.git("switch", "-q", "-c", branch, "origin/main")
	f.write(file, content)
	f.git("commit", "-q", "-m", "add "+file)
}

// tick is one round of landing, by a machine that knows only what was published.
func (f *fixture) tick() error {
	f.t.Helper()
	return tickWith(newTrib(f.repo, f.backend, f.out))
}

func tickWith(t *Trib) error {
	ctx := context.Background()
	ref, _, err := t.sync(ctx, "main")
	if err != nil {
		return err
	}
	_, err = (&lander{Trib: t, branch: "main"}).next(ctx, ref)
	return err
}

func (f *fixture) queued() *Queue {
	f.t.Helper()
	s, err := f.Snapshot(context.Background(), "main")
	if err != nil {
		f.t.Fatal(err)
	}
	return s.Queue
}

func (f *fixture) remoteMain() string {
	commit, _, _ := strings.Cut(f.git("ls-remote", "origin", "refs/heads/main"), "\t")
	return commit
}

func TestLandReusesEvidence(t *testing.T) {
	a, b := twoMachines(t)
	base := a.remoteMain()
	a.git("switch", "-q", "-c", "work")
	a.write("x", "")
	if err := a.Commit(context.Background(), "", []string{"-m", "add x", "--author", "Ann <ann@example.com>"}); err != nil {
		t.Fatal(err)
	}
	stop := b.watch()
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, b.out)
	}
	landed := a.remoteMain()
	eventually(t, "the tag follows", func() bool { return a.sharedTag() == landed })
	stop()
	// b may have checked the first commit before the work arrived.
	if a.runs() > 2 {
		t.Errorf("ran the check %d times, want no more for landing", a.runs())
	}
	if got, want := a.git("log", "-1", "--format=%P", landed), base+" "+a.git("rev-parse", "work"); got != want {
		t.Errorf("parents = %s, want %s", got, want)
	}
	q := a.queued()
	if len(q.Requests) != 0 || len(q.Landed) != 1 || q.Landed[0].Commit != landed || q.Landed[0].Branch != "work" || q.Landed[0].Title != "add x" {
		t.Errorf("queue = %+v", q)
	}
	if out := a.out.String(); !strings.Contains(out, "landed on main as "+short(landed)) {
		t.Errorf("got:\n%s", out)
	}
	if err := a.land(); err != nil { // again, with nothing new
		t.Error(err)
	}
	if a.remoteMain() != landed {
		t.Error("landed the same work twice")
	}
}

func TestLandInOrderAndCheckTheMerge(t *testing.T) {
	a, b := twoMachines(t)
	a.work("one", "one", "")
	a.handOver()
	time.Sleep(1100 * time.Millisecond) // commit times are only good to a second
	a.work("alpha", "two", "")
	a.handOver()
	if q := a.queued(); len(q.Requests) != 2 || q.Requests[0].Branch != "one" || q.Requests[1].State != "waiting" {
		t.Fatalf("queue = %+v", q)
	}
	for range 2 {
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	q := a.queued()
	if len(q.Landed) != 2 || q.Landed[0].Branch != "alpha" || q.Landed[1].Branch != "one" || q.Landed[1].Waited < 1 {
		t.Fatalf("queue = %+v", q)
	}
	if a.runs() != 2 {
		t.Errorf("ran the check %d times, want 2", a.runs())
	}
	// The merges carry the evidence, so verifying main has nothing left to do.
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if a.runs() != 2 {
		t.Error("checked landed work again")
	}
	timings := a.see().Timings
	if len(timings) != 2 || timings[0].By != "land" {
		t.Errorf("timings = %+v", timings)
	}
}

func TestConflictIsHandedBackUntilFixed(t *testing.T) {
	a, b := twoMachines(t)
	a.work("one", "same", "1\n")
	a.handOver()
	a.git("switch", "-q", "main")
	a.work("two", "same", "2\n")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	a.handOver()
	landed := a.remoteMain()
	for range 2 { // each a new process
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(b.out.String(), "handed back"); n != 1 {
		t.Errorf("handed back %d times, want 1:\n%s", n, b.out)
	}
	if a.remoteMain() != landed {
		t.Error("main moved")
	}
	q := a.queued()
	if len(q.Requests) != 1 || q.Requests[0].State != "returned" || !strings.Contains(q.Requests[0].Why, "conflicts with main") || !strings.HasSuffix(q.Requests[0].Why, " in same") {
		t.Fatalf("queue = %+v", q)
	}

	a.repo.git("merge", "-q", "origin/main") // conflicts
	a.write("same", "2\n")                   // keep ours, which leaves the files as they were
	if err := a.Commit(context.Background(), "", []string{"-m", "merge main"}); err != nil {
		t.Fatal(err)
	}
	stop := b.watch()
	if err := a.land(); err != nil {
		t.Errorf("%v\n%s", err, b.out)
	}
	stop()
}

func TestFailingWorkIsHandedBackAndTheRestLands(t *testing.T) {
	a, b := twoMachines(t)
	a.work("bad", "broken", "")
	a.handOver()
	a.work("good", "fine", "")
	stop := b.watch()
	if err := a.land(); err != nil {
		t.Errorf("%v\n%s", err, b.out)
	}
	a.git("switch", "-q", "bad")
	a.git("commit", "-q", "--allow-empty", "-m", "try again")
	if err := a.land(); !errors.Is(err, errReturned) {
		t.Errorf("err = %v, want errReturned", err)
	}
	stop()
	if out := a.out.String(); !strings.Contains(out, "handed back: good failed once merged with main at") || strings.Contains(out, "without this work") {
		t.Errorf("got:\n%s", out)
	}
	if _, err := a.repo.git("cat-file", "-e", a.remoteMain()+":broken"); err == nil {
		t.Error("broken work landed")
	}
}

func TestBrokenMainIsNotBlamedOnTheWorkAndCanBeFixed(t *testing.T) {
	a, b := twoMachines(t)
	a.push("broken") // straight past the queue
	a.work("innocent", "x", "")
	a.handOver()
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if q := a.queued(); len(q.Requests) != 1 || !strings.Contains(q.Requests[0].Why, "good fails without this work too") {
		t.Errorf("queue = %+v", q)
	}
	a.git("switch", "-q", "-c", "fix", "origin/main")
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "fix")
	a.handOver()
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if q := a.queued(); len(q.Landed) != 1 || q.Landed[0].Branch != "fix" {
		t.Errorf("queue = %+v", q)
	}
}

func TestPushingOnTopTakesWorkBack(t *testing.T) {
	a, b := twoMachines(t)
	before := a.remoteMain()
	a.work("work", "x", "")
	a.handOver()
	a.git("commit", "-q", "--allow-empty", "-m", "not yet")
	a.git("push", "-q", "origin", "work")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if a.remoteMain() != before || len(a.queued().Requests) != 0 {
		t.Error("landed work that was taken back")
	}
}

// moveBackend pushes to main while the first check runs.
type moveBackend struct {
	Backend
	move func()
}

func (m *moveBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	if m.move != nil {
		m.move()
		m.move = nil
	}
	return m.Backend.Run(ctx, job, out)
}

func TestLandAgainWhenMainMoves(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	a.handOver()
	a.git("switch", "-q", "main")
	b.backend = &moveBackend{b.backend, func() { a.push("sneaky") }}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if a.remoteMain() != a.git("rev-parse", "main") {
		t.Fatal("landing overwrote a newer main")
	}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	a.git("fetch", "-q", "origin")
	a.git("cat-file", "-e", "origin/main:sneaky")
	a.git("cat-file", "-e", "origin/main:x")
}

func TestRefusedLandingIsShownAndDoesNotStopVerifying(t *testing.T) {
	a, b := twoMachines(t)
	remote := a.git("remote", "get-url", "origin")
	hook := filepath.Join(remote, "hooks", "update")
	os.MkdirAll(filepath.Dir(hook), 0o755)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntest $1 != refs/heads/main\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	main := a.remoteMain()
	a.work("work", "x", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "the reason shows", func() bool { return strings.Contains(a.queued().Error, "hook declined") })
	eventually(t, "main is verified anyway", func() bool { return a.sharedTag() == main })
	os.Remove(hook)
	eventually(t, "the work lands", func() bool { q := a.queued(); return len(q.Landed) == 1 && q.Error == "" })
	stop()
	if a.runs() != 2 {
		t.Errorf("ran the check %d times, want 2", a.runs())
	}
	// The pass was remembered across attempts, and so was its evidence.
	if msg := a.git("log", "-1", "--format=%B", a.remoteMain()); !strings.Contains(msg, trailerName+": good passed") {
		t.Errorf("no evidence in:\n%s", msg)
	}
}

func TestBrokenConfigIsHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "trib.yaml", "stages: []\n")
	a.handOver()
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if q := a.queued(); len(q.Requests) != 1 || !strings.Contains(q.Requests[0].Why, "no stages defined") {
		t.Errorf("queue = %+v", q)
	}
}

func TestLandNeedsABranch(t *testing.T) {
	a, _ := twoMachines(t)
	if err := a.land(); err == nil || !strings.Contains(err.Error(), "already on main") {
		t.Errorf("err = %v", err)
	}
}
