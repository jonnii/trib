package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jonnii/trib/internal/config"
)

// inSteps is trib commit as someone runs it, in a new process each time.
func (f *fixture) inSteps(message string, limit time.Duration) (string, error) {
	f.t.Helper()
	f.out.Reset()
	t := newTrib(f.repo, f.backend, f.out)
	err := t.CommitInSteps(context.Background(), CommitOptions{}, []string{"-m", message}, limit, func() *exec.Cmd {
		self, err := os.Executable()
		if err != nil {
			f.t.Fatal(err)
		}
		return exec.Command(self, "commit", "-worker")
	})
	return f.out.String(), err
}

func (f *fixture) checking(command string) {
	f.t.Helper()
	f.write("trib.yaml", "checks:\n  good: "+strings.ReplaceAll(command, "LOG", f.log)+"\nstages:\n  - name: fast\n    checks: [good]\n")
}

func TestCommitCanBeWaitedForInSteps(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	f.checking("echo ran >>LOG; until test -e LOG.go; do sleep 0.05; done")
	out, err := f.inSteps("slow", 500*time.Millisecond)
	if !errors.Is(err, ErrChecking) || !strings.Contains(out, "run the same command again") {
		t.Fatalf("err = %v, said\n%s", err, out)
	}
	if f.git("rev-parse", "HEAD") != head {
		t.Fatal("committed before the check was done")
	}
	os.WriteFile(f.log+".go", nil, 0o644)
	if out, err = f.inSteps("slow", 0); err != nil {
		t.Fatalf("%v, said\n%s", err, out)
	}
	if f.runs() != 1 || !strings.Contains(f.git("log", "-1", "--format=%B"), "good passed") {
		t.Errorf("ran %d times, and committed\n%s", f.runs(), f.git("log", "-1", "--format=%B"))
	}
}

func TestChecksThatEndedUnheardStillCount(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; sleep 0.5; echo it is wrong; exit 1")
	if _, err := f.inSteps("bad", 100*time.Millisecond); !errors.Is(err, ErrChecking) {
		t.Fatalf("err = %v", err)
	}
	at, err := f.repo.steps()
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the check is done", func() bool { id, _, _ := at.running(); return id == "" })
	out, err := f.inSteps("bad", 0)
	if !errors.Is(err, ErrChecksFailed) || strings.Count(out, "it is wrong") != 1 || f.runs() != 2 {
		t.Errorf("err = %v after %d runs, said\n%s", err, f.runs(), out)
	}
}

func TestAFailureShowsBeforeItIsMadeSure(t *testing.T) {
	f := newFixture(t)
	f.write(".gitignore", "old\n")
	// It can't stand what it left itself, and takes its time without that.
	f.checking("if test -e old; then echo old files; exit 1; fi; touch old; until test -e LOG.go; do sleep 0.05; done")
	os.WriteFile(f.log+".go", nil, 0o644)
	if out, err := f.inSteps("first", 0); err != nil {
		t.Fatalf("%v, said\n%s", err, out)
	}
	os.Remove(f.log + ".go")
	f.write("a", "")
	out, err := f.inSteps("second", 0)
	if !errors.Is(err, ErrChecksFailed) || !strings.Contains(out, "old files") || !strings.Contains(out, "making sure") {
		t.Fatalf("err = %v, said\n%s", err, out)
	}
	os.WriteFile(f.log+".go", nil, 0o644)
	if out, err = f.inSteps("second", 0); err != nil || !strings.Contains(out, "passed without them") {
		t.Fatalf("%v, said\n%s", err, out)
	}
}

func TestOtherFilesStopTheChecksOfTheOnesBefore(t *testing.T) {
	f := newFixture(t)
	f.checking("echo ran >>LOG; test -e quick || sleep 60")
	if _, err := f.inSteps("slow", 500*time.Millisecond); !errors.Is(err, ErrChecking) {
		t.Fatalf("err = %v", err)
	}
	f.write("quick", "")
	start := time.Now()
	if out, err := f.inSteps("quick", 0); err != nil {
		t.Fatalf("%v, said\n%s", err, out)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("waited %s for checks that nobody needs", took)
	}
}

func TestACheckGetsOnlyTheVariablesItDeclares(t *testing.T) {
	os.Setenv("TRIB_TEST_ONE", "1")
	os.Setenv("TRIB_TEST_TWO", "2")
	f := newFixture(t)
	yaml := "checks:\n  good:\n    run: test \"$TRIB_TEST_ONE$TRIB_TEST_TWO\" = WANT && git --version\n    env: [TRIB_TEST_ONE]\nstages:\n  - name: fast\n    checks: [good]\n"
	f.write("trib.yaml", strings.ReplaceAll(yaml, "WANT", "1"))
	if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", "one"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	with, without := Check{Run: "x", Env: []string{}}, Check{Run: "x"}
	if with.Equal(without) || with.Asks() == without.Asks() || (input{}).key(plannedCheck{Check: with}) == (input{}).key(plannedCheck{Check: without}) {
		t.Error("a check that gets no variables counts as one that gets them all")
	}
	if _, err := config.Parse([]byte(strings.ReplaceAll(yaml, "[TRIB_TEST_ONE]", "[A=1]"))); err == nil {
		t.Error("accepted a value in env")
	}
}

func TestStagedChecksLeaveWatcherStateAlone(t *testing.T) {
	f := newFixture(t)
	f.write("new", "file")
	live := &reporter{}
	f.live = live
	f.history.recordPass("watcher", pastPass{took: time.Second, on: ""})
	out := f.Trib.out
	if err := f.CheckStaged(t.Context(), CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	if f.live != live || f.Trib.out != out || len(f.history.passed) != 1 || f.history.passed["watcher"].took != time.Second {
		t.Fatal("commit worker changed watcher state")
	}
}

func TestFollowReportsEachFailedCheckOnce(t *testing.T) {
	at := steps{log: filepath.Join(t.TempDir(), "progress")}
	const log = `{"id":"one"}
{"failed":"build, test"}
{"failed":"test"}
{"failed":"build, test"}
{"failed":"lint"}
`
	if err := os.WriteFile(at.log, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		tr := Trib{out: io.Discard}
		got, err := tr.follow(ctx, at, "one", false)
		if err != nil || got.Failed != "build, test, test, lint" {
			t.Fatalf("failed checks: %q, %v", got.Failed, err)
		}
	})
}
