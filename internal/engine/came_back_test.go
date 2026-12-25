package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// saying returns what a command printed.
func (f *fixture) saying(run func() error) (string, error) {
	f.out.Reset()
	err := run()
	return f.out.String(), err
}

func (f *fixture) landNow() error {
	return f.Land(context.Background(), "main", LandOptions{Wait: WaitOptions{NoWait: true}})
}

// commitHearing is trib commit for work that is meant to land on main.
func (f *fixture) commitHearing() (string, error) {
	return f.saying(func() error { return f.commitFor("main") })
}

func wantAll(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("want %q in:\n%s", p, out)
		}
	}
}

func TestLandingWithoutWaitingSaysWhereItIs(t *testing.T) {
	a, b := twoMachines(t)
	a.work("one", "x", "")
	out, err := a.saying(a.landNow)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "handed over one", nextInQueue, "No need to wait", "Skip polling", "trib reconcile")
	a.git("switch", "-q", "-c", "two")
	a.write("y", "")
	a.git("commit", "-q", "-m", "add y")
	if out, err = a.saying(a.landNow); err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "handed over two", "two queued, 1 ahead")
	b.mustTick()
	b.mustTick()
	b.mustTick()
	if out, err = a.saying(a.landNow); err != nil || !strings.Contains(out, "on main") || strings.Contains(out, "handed over two,") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

func TestWorkThatCameBackIsSaidByTheNextCommand(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	a.work("one", "broken", "")
	a.handOver()
	b.mustTick()

	// On top of it.
	a.git("switch", "-q", "-c", "two")
	a.git("rm", "-q", "broken")
	a.write("y", "")
	out, err := a.commitHearing()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantAll(t, out, "handed back: add broken (one)", "two is built on it", "Fix it on one", "trib explain -only one")

	// Beside it.
	a.git("switch", "-q", "-c", "three", "origin/main")
	out, err = a.saying(func() error { return a.Start(ctx, "main", "Something else") })
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, out, "handed back: add broken (one)", "or trib drop")

	// On the branch itself, first as it was and then with a fix.
	a.git("switch", "-q", "one")
	before := a.atRemote("refs/trib/requests/main/one")
	out, err = a.saying(a.landNow)
	if !errors.Is(err, ErrReturned) || a.atRemote("refs/trib/requests/main/one") != before {
		t.Errorf("err = %v, want it to leave the request alone\n%s", err, out)
	}
	wantAll(t, out, "handed back: ", "trib land -again")
	a.git("rm", "-q", "broken")
	a.write("z", "")
	if out, err = a.commitHearing(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantAll(t, out, "Fix it here if your newer commits don't already")
	if out, err = a.saying(a.landNow); err != nil || strings.Contains(out, "handed back: ") {
		t.Errorf("err = %v\n%s", err, out)
	}
	a.write("w", "")
	if out, err = a.commitHearing(); err != nil || strings.Contains(out, "handed back: ") {
		t.Errorf("it was handed over again, but err = %v\n%s", err, out)
	}
}

func TestWorkThatCameBackIsLeftToItsWorktree(t *testing.T) {
	a, b := twoMachines(t)
	a.work("one", "broken", "")
	a.handOver()
	b.mustTick()
	a.git("switch", "-q", "main")
	a.git("worktree", "add", "-q", t.TempDir()+"/one", "one")
	a.git("switch", "-q", "-c", "three", "origin/main")
	if out, err := a.saying(func() error { return a.Start(context.Background(), "main", "Something else") }); err != nil || strings.Contains(out, "handed back: ") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

func TestCommitWithoutItsRemote(t *testing.T) {
	a, _ := twoMachines(t)
	a.git("switch", "-q", "-c", "work")
	a.git("remote", "set-url", "origin", t.TempDir()+"/gone")
	a.write("x", "")
	out, err := a.commitHearing()
	if err != nil || strings.Contains(out, "gone") {
		t.Errorf("err = %v\n%s", err, out)
	}
}
