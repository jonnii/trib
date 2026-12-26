package engine

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// unsteady commits a check that counts its runs, and fails while a file outside
// the repository is there or the change has one called broken.
func (f *fixture) unsteady() (outage string) {
	f.t.Helper()
	f.checking("echo ran >>LOG; test ! -e LOG.outage && test ! -e broken")
	f.git("commit", "-q", "-m", "the check")
	return f.log + ".outage"
}

func (f *fixture) refused(message string) string {
	f.t.Helper()
	head := f.git("rev-parse", "HEAD")
	f.out.Reset()
	err := f.Commit(f.t.Context(), CommitOptions{}, []string{"-m", message})
	if !errors.Is(err, ErrChecksFailed) || f.git("rev-parse", "HEAD") != head {
		f.t.Fatalf("err = %v, said\n%s", err, f.out)
	}
	return f.out.String()
}

func TestCommitBlamesTheChange(t *testing.T) {
	f := newFixture(t)
	f.unsteady()
	f.write("broken", "")
	out := f.refused("bad")
	if f.runs() != 5 || !strings.Contains(out, "it passes without your change") || !strings.Contains(out, "it failed all 4 times with your change") || strings.Contains(out, "isn't why") {
		t.Errorf("%d runs, said\n%s", f.runs(), out)
	}
}

func TestCommitSaysThatTheChangeIsNotWhy(t *testing.T) {
	f := newFixture(t)
	os.WriteFile(f.unsteady(), nil, 0o644)
	f.write("a", "")
	out := f.refused("good")
	if f.runs() != 3 || !strings.Contains(out, "it fails without your change too") || !strings.Contains(out, "your change isn't why good failed") {
		t.Errorf("%d runs, said\n%s", f.runs(), out)
	}
	if strings.Contains(out, "earlier commit") {
		t.Errorf("blames the branch, which has no commits of its own:\n%s", out)
	}
}

func TestCommitSaysThatTheBranchMayBeWhy(t *testing.T) {
	f := newFixture(t)
	f.unsteady()
	f.git("update-ref", "refs/remotes/origin/main", "HEAD")
	f.git("checkout", "-q", "-b", "topic")
	f.write("broken", "")
	f.git("commit", "-q", "-m", "broke it")
	f.write("a", "")
	head := f.git("rev-parse", "HEAD")
	err := f.Commit(t.Context(), CommitOptions{Target: "main"}, []string{"-m", "good"})
	if out := f.out.String(); !errors.Is(err, ErrChecksFailed) || !strings.Contains(out, "An earlier commit of this branch may be") || f.git("rev-parse", "HEAD") != head {
		t.Errorf("err = %v, said\n%s", err, out)
	}
}

// A check that fails once and then passes is a pass, also in a checkout of its own.
func TestCommitTriesAFailedCheckAgain(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; echo no luck; test $(wc -l <LOG) -gt 1")
	if err := f.Commit(t.Context(), CommitOptions{}, []string{"-m", "lucky"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if message := f.git("log", "-1", "--format=%B"); f.runs() != 2 || !strings.Contains(message, "failed=1") || !strings.Contains(f.out.String(), "no luck") {
		t.Errorf("%d runs, committed\n%s\nsaid\n%s", f.runs(), message, f.out)
	}
}

// Failing twice in a row isn't enough to blame a change, if the check then passes with it.
func TestCommitBlamesNobodyForWhatFailsAtRandom(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; test $(wc -l <LOG) -gt 2")
	f.git("commit", "-q", "-m", "the check")
	f.write("a", "")
	if err := f.Commit(t.Context(), CommitOptions{}, []string{"-m", "good"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	message, out := f.git("log", "-1", "--format=%B"), f.out.String()
	if f.runs() != 4 || !strings.Contains(message, "failed=2") || !strings.Contains(out, "it failed 2 of 3 times with your change, so it fails at random") {
		t.Errorf("%d runs, committed\n%s\nsaid\n%s", f.runs(), message, out)
	}
}

func TestCommitComparesOnlyTheSameCheck(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; false")
	out := f.refused("another check")
	if f.runs() != 2 || !strings.Contains(out, "nothing to compare with") {
		t.Errorf("%d runs, said\n%s", f.runs(), out)
	}
}

// A check that sees none of the changed files can't fail because of them.
func TestCommitNeedsNoRunIfTheCheckSeesNoChange(t *testing.T) {
	f := newFixture(t)
	f.write("trib.yaml", "checks:\n  good:\n    run: echo ran >>"+f.log+"; false\n    files: [seen]\nstages:\n  - name: fast\n    checks: [good]\n")
	f.write("seen", "")
	f.git("commit", "-q", "-m", "the check")
	f.write("a", "")
	out := f.refused("elsewhere")
	if f.runs() != 2 || !strings.Contains(out, "your change isn't why good failed") {
		t.Errorf("%d runs, said\n%s", f.runs(), out)
	}
}

// Whoever waits hears of a failure before it is sure, and what comes of it the next time.
func TestCommitInStepsSaysWhoIsToBlame(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; test $(wc -l <LOG) = 1 || until test -e LOG.go; do sleep 0.05; done; false")
	f.git("commit", "-q", "-m", "the check")
	f.write("a", "")
	out, err := f.inSteps("good", 0)
	if !errors.Is(err, ErrChecksFailed) || !strings.Contains(out, "whether your change is why") {
		t.Fatalf("err = %v, said\n%s", err, out)
	}
	os.WriteFile(f.log+".go", nil, 0o644)
	out, err = f.inSteps("good", 0)
	if !errors.Is(err, ErrChecksFailed) || !strings.Contains(out, "your change isn't why good failed") || f.runs() != 3 {
		t.Errorf("err = %v after %d runs, said\n%s", err, f.runs(), out)
	}
}
