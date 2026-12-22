package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixture is a throwaway repository. Its check appends to a log outside the
// repository each time it runs, so tests can tell running from skipping.
type fixture struct {
	*Trib
	t   *testing.T
	out *bytes.Buffer
	log string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		t.Setenv(k, v)
	}
	repo := Repo{t.TempDir()}
	out := &bytes.Buffer{}
	f := &fixture{&Trib{repo, newLocal(repo, 2), out}, t, out, filepath.Join(t.TempDir(), "log")}
	f.git("init", "-q", "-b", "main")
	f.write("trib.yaml", "checks:\n  good: echo ran >> "+f.log+"; test ! -e broken\nstages:\n  - name: fast\n    checks: [good]\n")
	f.git("commit", "-q", "-m", "first")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, err := f.repo.git(args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo.Dir, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.git("add", name)
}

func (f *fixture) runs() int {
	data, _ := os.ReadFile(f.log)
	return strings.Count(string(data), "ran")
}

func (f *fixture) run() error { return f.Run(context.Background(), "main", "") }

func (f *fixture) wantTag(ref string) {
	f.t.Helper()
	if got, want := f.git("rev-parse", "confidence/fast"), f.git("rev-parse", ref); got != want {
		f.t.Errorf("confidence/fast = %s, want %s (%s)", got, want, ref)
	}
}

func TestRunMovesTagOnlyWhenChecksPass(t *testing.T) {
	f := newFixture(t)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.wantTag("main")

	f.write("broken", "")
	f.git("commit", "-q", "-m", "break it")
	if err := f.run(); err != errChecksFailed {
		t.Fatalf("err = %v, want errChecksFailed", err)
	}
	f.wantTag("main~1")

	f.git("rm", "-q", "broken")
	f.git("commit", "-q", "-m", "fix it")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.wantTag("main")

	before := f.runs()
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.runs() != before {
		t.Error("ran checks with nothing past the tag")
	}
	if list := f.git("worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Errorf("checkouts left behind:\n%s", list)
	}
}

func TestCommitEvidenceIsReused(t *testing.T) {
	f := newFixture(t)
	f.write("a", "1")
	if err := f.Commit(context.Background(), "", []string{"-m", "add a"}); err != nil {
		t.Fatal(err)
	}
	if f.runs() != 1 {
		t.Fatalf("check ran %d times, want 1", f.runs())
	}
	// Rewording keeps the files, so the evidence still holds.
	f.git("commit", "-q", "--amend", "-m", "reworded\n\n"+f.git("log", "-1", "--format=%B")+"\n\nmore text")
	if err := f.Status("main"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "proven   good") {
		t.Errorf("status doesn't show the evidence:\n%s", f.out)
	}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.runs() != 1 {
		t.Error("ran a check that had evidence")
	}
	f.wantTag("main")

	// Evidence for other content must not count.
	f.write("a", "2")
	f.git("commit", "-q", "-m", "change a")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.runs() != 2 {
		t.Error("reused evidence for different files")
	}
}

func TestEvidenceKeyCoversFilesAndCommand(t *testing.T) {
	key := evidenceKey("tree", "command")
	if key == evidenceKey("other", "command") || key == evidenceKey("tree", "other") {
		t.Error("different work has the same key")
	}
}

func TestCommitChecksOnlyStagedFiles(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	f.write("broken", "")
	// Removing it from disk without staging that must not hide it.
	os.Remove(filepath.Join(f.repo.Dir, "broken"))
	if err := f.Commit(context.Background(), "", []string{"-m", "bad"}); err != errChecksFailed {
		t.Fatalf("err = %v, want errChecksFailed", err)
	}
	if f.git("rev-parse", "HEAD") != head {
		t.Error("committed despite a failing check")
	}
}

func TestCancelStopsWhatACheckStarted(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := f.backend.Run(ctx, Job{Check: "slow", Command: "sleep 30 & sleep 30", Commit: "HEAD"}, f.out)
	if err == nil {
		t.Error("a cancelled job must not report a result")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %s to stop", d)
	}
}

func TestParseTrailers(t *testing.T) {
	message := "title\n\nTrib-Evidence: test passed key=aa run=1s new=field\n\nmiddle\n" +
		"Trib-Evidence: lint failed key=bb\nTrib-Evidence: junk\nTrib-Evidence: vet passed key=cc\n"
	if got := strings.Join(parseTrailers(message), " "); got != "aa cc" {
		t.Errorf("got %q, want \"aa cc\"", got)
	}
}

func TestConfigRejectsMistakes(t *testing.T) {
	for name, data := range map[string]string{
		"empty":           "",
		"no stages":       "checks: {a: b}",
		"stage no checks": "stages: [{name: fast}]",
		"unknown check":   "checks: {a: b}\nstages: [{name: fast, checks: [c]}]",
		"unknown field":   "checks: {a: b}\nstages: [{name: fast, checks: [a], tga: x}]",
		"name with space": "checks: {a b: c}\nstages: [{name: fast, checks: [a b]}]",
		"empty command":   "checks: {a: \"\"}\nstages: [{name: fast, checks: [a]}]",
		"duplicate stage": "checks: {a: b}\nstages: [{name: x, checks: [a]}, {name: x, checks: [a]}]",
	} {
		if _, err := parseConfig([]byte(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
