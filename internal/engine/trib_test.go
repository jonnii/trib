package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "commit" {
		// Run the commit worker in the repository prepared by the parent.
		worker, err := Open(".", os.Stdout, Options{Jobs: 2})
		if err == nil {
			err = worker.CheckStaged(context.Background(), CommitOptions{})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// Checkouts are kept here, and not with the ones of whoever runs the tests.
	cache, err := os.MkdirTemp("", "trib-test-")
	if err != nil {
		panic(err)
	}
	// The repositories here are too young to need cleaning, and git would start a program
	// after every fetch and push to find that out. Nor do they borrow objects, which a push
	// would start two more to look into.
	for name, value := range testSecrets {
		os.Setenv(secretPrefix+name, value)
	}
	notYetWait, notYetMost = 50*time.Millisecond, 50*time.Millisecond
	askEvery = 50 * time.Millisecond
	config := filepath.Join(cache, "gitconfig")
	if err := os.WriteFile(config, []byte("[maintenance]\n\tauto = false\n[receive]\n\tautogc = false\n[pack]\n\tthreads = 1\n[core]\n\talternateRefsCommand = true\n"), 0o644); err != nil {
		panic(err)
	}
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": config, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		os.Setenv(k, v)
	}
	// Isolate TRIB checkouts without giving each shard a cold Go build cache.
	// Keep the toolchain's configured path, including settings from go env -w.
	buildCache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		panic(err)
	}
	os.Setenv("GOCACHE", strings.TrimSpace(string(buildCache)))
	os.Setenv("XDG_CACHE_HOME", cache)
	os.Setenv("PATH", testAdapter(cache)+":"+os.Getenv("PATH"))
	os.Setenv(adapter.PrivatePrefix+"SECRET", "hush")
	runGit = simulated(fixtureTransport(testGit))
	newReportStorage = simulatedReports
	runProgram = simulatedPrograms(runProgram)
	environmentClient.Transport = simulatedSites{http.DefaultTransport}
	debug.SetGCPercent(400) // there is little to collect, and the processors have enough to do
	code := m.Run()
	reportGitCosts()
	os.RemoveAll(cache)
	os.Exit(code)
}

// gitRan counts how often trib and the tests ran git, by directory.
var gitRan sync.Map

func gitRuns(dir string) int {
	if n, ok := gitRan.Load(dir); ok {
		return int(n.(*atomic.Int64).Load())
	}
	return 0
}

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
	t.Parallel()
	return newSerialFixture(t)
}

func newSerialFixture(t *testing.T) *fixture {
	t.Helper()
	repo := Repo{Dir: t.TempDir()}
	out := &bytes.Buffer{}
	f := &fixture{newTrib(repo, newLocal(repo, 2), out), t, out, filepath.Join(t.TempDir(), "log")}
	f.copy(filepath.Join(templates(), "work"), repo.Dir)
	f.write("trib.yaml", "checks:\n  good: echo ran >> "+f.log+"; test ! -e broken\nstages:\n  - name: fast\n    checks: [good]\n")
	f.git("commit", "-q", "-m", "first")
	return f
}

// templates holds two new repositories, since copying one is quicker than making it.
var templates = sync.OnceValue(func() string {
	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "templates")
	for _, args := range [][]string{{"work"}, {"--bare", "bare"}} {
		args = append([]string{"init", "-q", "-b", "main", "--template="}, args...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			panic(err)
		}
		if _, err := (Repo{Dir: dir}).run(args...); err != nil {
			panic(err)
		}
	}
	return dir
})

func (f *fixture) copy(from, to string) {
	f.t.Helper()
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, err := f.repo.git(args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// fixtureHistory builds many related commits without changing the checkout.
// Parents can be existing commits or refs created earlier in the same import.
type fixtureHistory struct{ strings.Builder }

func (h *fixtureHistory) commit(ref, parent, title string) {
	fmt.Fprintf(h, "commit %s\ncommitter t <t@example.com> now\ndata %d\n%s\nfrom %s\n", ref, len(title)+1, title, parent)
}

func (h *fixtureHistory) write(file, content string) {
	fmt.Fprintf(h, "M 100644 inline %q\ndata %d\n%s\n", file, len(content), content)
}

func (h *fixtureHistory) store(f *fixture) {
	f.t.Helper()
	if _, err := f.repo.commands().Input(f.t.Context(), h.String(), "fast-import", "--quiet", "--date-format=now"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	at := filepath.Join(f.repo.Dir, name)
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(content), 0o644); err != nil {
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
	if err := f.run(); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("err = %v, want ErrChecksFailed", err)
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

// twoMachines returns two clones of one remote, with a commit already pushed.
func twoMachines(t *testing.T) (a, b *fixture) {
	t.Helper()
	return shareFixture(t, newFixture(t))
}

// Evidence rounds to milliseconds and skips zero durations. Give checks whose
// timings we assert enough work to register even on a fast machine.
func timedMachines(t *testing.T) (a, b *fixture) {
	t.Helper()
	a = newFixture(t)
	a.checking("sleep 0.01; echo ran >> LOG; test ! -e broken")
	a.git("commit", "-q", "--amend", "--no-edit")
	return shareFixture(t, a)
}

func shareFixture(t *testing.T, a *fixture) (*fixture, *fixture) {
	t.Helper()
	head := a.git("rev-parse", "--verify", "main") + "\n"
	// This comes to the same as a push and a clone, which take about 15 programs.
	remote, dir := t.TempDir(), t.TempDir()
	a.copy(filepath.Join(templates(), "bare"), remote)
	a.copy(filepath.Join(a.repo.Dir, ".git", "objects"), filepath.Join(remote, "objects"))
	put := func(at, more string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(at, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := file.WriteString(more); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(remote, "refs", "heads", "main"), head)
	own := filepath.Join(a.repo.Dir, ".git")
	put(filepath.Join(own, "config"), "[remote \"origin\"]\n\turl = "+remote+"\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n")
	put(filepath.Join(own, "refs", "remotes", "origin", "main"), head)
	a.copy(a.repo.Dir, dir)
	own = filepath.Join(dir, ".git")
	put(filepath.Join(own, "config"), "[branch \"main\"]\n\tremote = origin\n\tmerge = refs/heads/main\n")
	put(filepath.Join(own, "refs", "remotes", "origin", "HEAD"), "ref: refs/remotes/origin/main\n")
	repo, out := Repo{Dir: dir}, &bytes.Buffer{}
	b := &fixture{newTrib(repo, newLocal(repo, 2), out), t, out, a.log}
	return a, b
}

func (f *fixture) push(file string) {
	f.t.Helper()
	f.write(file, "")
	f.git("commit", "-q", "-m", file)
	f.git("push", "-q", "origin", "main")
}

func TestTagsAreShared(t *testing.T) {
	a, b := twoMachines(t)
	for _, file := range []string{"one", "two"} {
		a.push(file)
		if err := a.run(); err != nil {
			t.Fatal(err)
		}
		// b already has the tag the second time, which plain git won't move.
		if _, err := b.Snapshot(context.Background(), "main"); err != nil {
			t.Fatal(err)
		}
		b.wantTag("origin/main")
	}
	before := b.runs()
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if b.runs() != before {
		t.Error("b checked a commit that a had already verified")
	}
}

// raceBackend lets another machine act while a check is running.
type raceBackend struct {
	Backend
	during func()
}

func (r raceBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	r.during()
	return r.Backend.Run(ctx, job, out)
}

func TestNewestVerifiedCommitWinsARace(t *testing.T) {
	t.Run("other machine verified a newer commit", func(t *testing.T) {
		a, b := twoMachines(t)
		b.backend = raceBackend{b.backend, func() {
			a.push("newer")
			if err := a.run(); err != nil {
				t.Error(err)
			}
		}}
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		a.wantTag("main")
		b.wantTag("origin/main")
	})
	t.Run("other machine verified an older commit", func(t *testing.T) {
		a, b := twoMachines(t)
		a.push("newer")
		b.backend = raceBackend{b.backend, func() {
			if _, err := a.repo.git("push", "-q", "origin", "main~1:refs/tags/confidence/fast"); err != nil {
				t.Error(err)
			}
		}}
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		b.wantTag("origin/main")
		if got := b.git("ls-remote", "origin", "refs/tags/confidence/fast"); !strings.HasPrefix(got, a.git("rev-parse", "main")) {
			t.Errorf("remote tag is %s, want the newest commit", got)
		}
	})
}

func TestRefusedPushIsAnError(t *testing.T) {
	a, _ := twoMachines(t)
	hook := filepath.Join(a.git("remote", "get-url", "origin"), "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.run(); err == nil {
		t.Error("reported success without moving the tag")
	}
	if tags := a.git("tag"); tags != "" {
		t.Errorf("tag moved here but not on the remote: %s", tags)
	}
}

// said is what trib printed so far. It can still be running.
func (f *fixture) said() string {
	w := f.Trib.out.(*lockedWriter)
	w.mu.Lock()
	defer w.mu.Unlock()
	return f.out.String()
}

// watch runs Watch until stopped, including when a test fails early.
func (f *fixture) watch() (stop func()) { f.t.Helper(); return f.watchEvery(20 * time.Millisecond) }

func (f *fixture) watchEvery(interval time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- f.Watch(ctx, "main", "", interval, true) }()
	stop = sync.OnceFunc(func() {
		f.t.Helper()
		cancel()
		if err := <-done; err != nil {
			f.t.Errorf("Watch returned %v", err)
		}
	})
	f.t.Cleanup(stop)
	return stop
}

// onFakeClock runs a test on a clock that only moves on while everything in it waits, and
// not while git or a check runs. So a wait takes no time, and a slow machine can't run out of
// it. The clock stands still for the network and for a program that has to be stopped, so it
// can't go with those. Checks take no time at all on it, which matters to tests about how long
// they take. The fixtures have to be made before, and are the test's own meanwhile.
func onFakeClock(t *testing.T, test func(t *testing.T), fixtures ...*fixture) {
	t.Helper()
	now := time.Now()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(now)) // git and the file system have the real time
		for _, f := range fixtures {
			outer := f.t
			f.t = t
			defer func() { f.t = outer }()
		}
		test(t)
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("timed out waiting until %s", what)
}

// atRemote is what a ref of the remote holds, or empty. It looks right there, because
// tests that wait for something ask often, and ls-remote takes several programs.
func (f *fixture) atRemote(ref string) string {
	f.t.Helper()
	commit, err := Repo{Dir: f.git("remote", "get-url", "origin")}.ref(ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return commit
}

// remote runs git in the remote.
func (f *fixture) remote(args ...string) string {
	f.t.Helper()
	out, err := Repo{Dir: f.git("remote", "get-url", "origin")}.git(args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// sharedTag is the commit the remote's tag points at.
func (f *fixture) sharedTag() string {
	return f.atRemote("refs/tags/confidence/fast")
}

func TestWatchVerifiesNewCommitsAndChecksFailuresOnce(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		b.clean = true // or a failure would run a second time, without kept files
		stop := b.watch()
		good := a.git("rev-parse", "main")
		eventually(t, "the first commit is verified", func() bool { return a.sharedTag() == good })

		a.push("broken")
		eventually(t, "the broken commit is checked", func() bool { return a.runs() == 2 })
		time.Sleep(300 * time.Millisecond) // many polls
		if a.runs() != 2 {
			t.Errorf("checked the broken commit %d times, want 1", a.runs()-1)
		}
		if a.sharedTag() != good {
			t.Error("tag moved to a broken commit")
		}

		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "fix")
		a.git("push", "-q", "origin", "main")
		eventually(t, "the fix is verified", func() bool { return a.sharedTag() == a.git("rev-parse", "main") })
		stop()
	}, a, b)
}

func TestWatchRecoversWithoutRepeatingChecks(t *testing.T) {
	a, b := twoMachines(t)
	remote := a.git("remote", "get-url", "origin")
	hook := filepath.Join(remote, "hooks", "pre-receive")
	os.MkdirAll(filepath.Dir(hook), 0o755)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho x >> tries\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "a refused push is retried", func() bool {
			tries, _ := os.ReadFile(filepath.Join(remote, "tries"))
			return len(tries) >= 4
		})
		// Then the remote disappears for a while.
		os.Rename(remote, remote+".gone")
		time.Sleep(100 * time.Millisecond)
		os.Remove(filepath.Join(remote+".gone", "hooks", "pre-receive"))
		if err := os.Rename(remote+".gone", remote); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the tag is pushed", func() bool { return a.sharedTag() == a.git("rev-parse", "main") })
		stop()
		if a.runs() != 1 {
			t.Errorf("ran the check %d times, want 1", a.runs())
		}
	}, a, b)
}

func TestLocalIgnoresTheRemote(t *testing.T) {
	a, _ := twoMachines(t)
	a.local = true
	if err := a.run(); err != nil {
		t.Fatal(err)
	}
	a.wantTag("main")
	if got := a.git("ls-remote", "--tags", "origin"); got != "" {
		t.Errorf("pushed %s", got)
	}
}

func TestCommitEvidenceIsReused(t *testing.T) {
	f := newFixture(t)
	f.write("a", "1")
	if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", "add a"}); err != nil {
		t.Fatal(err)
	}
	if f.runs() != 1 {
		t.Fatalf("check ran %d times, want 1", f.runs())
	}
	// Rewording keeps the files, so the evidence still holds.
	f.git("commit", "-q", "--amend", "-m", "reworded\n\n"+f.git("log", "-1", "--format=%B")+"\n\nmore text")
	snapshot, err := f.Snapshot(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(snapshot.Stages[0].Checks, func(c CheckStatus) bool { return c.Name == "good" && c.Evidence != "" }) {
		t.Errorf("missing evidence: %+v", snapshot.Stages[0].Checks)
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
	if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", "bad"}); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("err = %v, want ErrChecksFailed", err)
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

// batch commits one file per name past a verified commit, then runs trib and
// returns what it printed.
func (f *fixture) batch(files ...string) string {
	f.t.Helper()
	if err := f.run(); err != nil {
		f.t.Fatal(err)
	}
	for _, file := range files {
		f.write(file, "")
		f.git("commit", "-q", "-m", "add "+file)
	}
	f.out.Reset()
	if err := f.run(); !errors.Is(err, ErrChecksFailed) {
		f.t.Fatalf("err = %v, want ErrChecksFailed", err)
	}
	return f.out.String()
}

func TestChecksRunAsAnotherUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	// trib commit gives checks a temporary directory that only their own user can enter.
	t.Setenv("TMPDIR", "/tmp")
	f := newSerialFixture(t)
	as, err := lookupAccount("nobody")
	if err != nil {
		t.Fatal(err)
	}
	f.backend.(*Local).as = as
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("trib.yaml", `checks:
  user: test "$(id -un) $(id -G)" = "nobody $(id -g nobody)" && test "$HOME" != "`+os.Getenv("HOME")+`"
  files: echo new > made && echo changed >> trib.yaml
  secret: "! cat `+secret+` && ! cat /proc/$PPID/environ"
stages:
  - name: fast
    checks: [user, files, secret]
`)
	f.git("commit", "-q", "-m", "second")
	if err := f.run(); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	f.wantTag("main")
}

func TestBlameNamesTheCulprit(t *testing.T) {
	files := []string{"a", "b", "c", "d", "e"}
	for i := range files {
		t.Run(files[i], func(t *testing.T) {
			f := newFixture(t)
			names := slices.Clone(files)
			names[i] = "broken"
			out := f.batch(names...)
			if want := "good: broken by " + short(f.git("rev-parse", ":/add broken")) + " add broken (t)"; !strings.Contains(out, want) {
				t.Errorf("want %q in:\n%s", want, out)
			}
		})
	}
}

func TestBlameTreatsAMergeAsOneChange(t *testing.T) {
	f := newFixture(t)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.git("checkout", "-q", "-b", "side")
	f.write("broken", "")
	f.git("commit", "-q", "-m", "inside the branch")
	f.git("checkout", "-q", "main")
	f.git("merge", "-q", "--no-ff", "-m", "merge side", "side")
	f.write("a", "")
	f.git("commit", "-q", "-m", "later")
	if err := f.run(); !errors.Is(err, ErrChecksFailed) {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "merge side (t)") {
		t.Errorf("didn't blame the merge:\n%s", f.out)
	}
}

func TestBlameDoesNotAccuseWhenTheCheckIsAtFault(t *testing.T) {
	t.Run("flaky", func(t *testing.T) {
		f := newFixture(t)
		f.clean = true // or the failure would be put down to kept files
		// Fails only the second time it runs, which is the batch's first check.
		f.write("trib.yaml", "checks:\n  good: echo ran >> "+f.log+"; test $(wc -l < "+f.log+") -ne 2\nstages:\n  - name: fast\n    checks: [good]\n")
		f.git("commit", "-q", "-m", "flaky check")
		out := f.batch("a", "b", "c")
		if !strings.Contains(out, "good: flaky") || strings.Contains(out, "broken by") {
			t.Errorf("want flaky:\n%s", out)
		}
	})
	t.Run("never passed", func(t *testing.T) {
		f := newFixture(t)
		if err := f.run(); err != nil {
			t.Fatal(err)
		}
		f.write("a", "")
		f.git("commit", "-q", "-m", "a")
		f.write("trib.yaml", "checks:\n  new: 'false'\nstages:\n  - name: fast\n    checks: [new]\n")
		f.git("commit", "-q", "-m", "add a check")
		if err := f.run(); !errors.Is(err, ErrChecksFailed) {
			t.Fatal(err)
		}
		if out := f.out.String(); !strings.Contains(out, "new: already fails at") {
			t.Errorf("want already fails:\n%s", out)
		}
	})
}

// holdBackend holds every job for one commit until released or cancelled.
type holdBackend struct {
	Backend
	commit  string
	reached chan struct{}
	release chan struct{}
}

func (h holdBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	if job.Commit == h.commit {
		select {
		case h.reached <- struct{}{}:
		default:
		}
		select {
		case <-h.release:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	return h.Backend.Run(ctx, job, out)
}

// watchHeldSearch starts a watcher whose search for what broke is stuck on the
// culprit, which is the middle commit of a batch of three.
func watchHeldSearch(t *testing.T) (a, b *fixture, hold holdBackend, stop func()) {
	t.Helper()
	a, b = twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"x", "broken", "y"} {
		a.write(file, "")
		a.git("commit", "-q", "-m", "add "+file)
	}
	a.git("push", "-q", "origin", "main")
	hold = holdBackend{b.backend, a.git("rev-parse", "main~1"), make(chan struct{}, 1), make(chan struct{})}
	b.backend = hold
	stop = b.watch()
	select {
	case <-hold.reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the search never started")
	}
	return a, b, hold, stop
}

func TestWatchVerifiesAFixDuringASearch(t *testing.T) {
	a, b, _, stop := watchHeldSearch(t)
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "fix")
	a.git("push", "-q", "origin", "main")
	eventually(t, "the fix is verified", func() bool { return a.sharedTag() == a.git("rev-parse", "main") })
	stop()
	if strings.Contains(b.out.String(), "broken by") {
		t.Errorf("named a culprit that was already fixed:\n%s", b.out)
	}
}

func TestWatchKeepsOneSearchWhileTheCheckStaysBroken(t *testing.T) {
	a, b, hold, stop := watchHeldSearch(t)
	runs := a.runs()
	a.push("z") // still broken
	// Once with kept files, and once more to be sure that those aren't to blame.
	eventually(t, "the newer commit is checked", func() bool { return a.runs() == runs+2 })
	close(hold.release)
	// The search still has to check the culprit and its parent, then both again.
	eventually(t, "the search finishes", func() bool { return a.runs() >= runs+6 })
	eventually(t, "the watcher names the culprit", func() bool {
		return strings.Contains(b.said(), "broken by "+short(hold.commit))
	})
	stop()
	out := b.out.String()
	if strings.Count(out, "finding what broke") != 1 || strings.Count(out, "broken by "+short(hold.commit)) != 1 {
		t.Errorf("want one search naming %s:\n%s", short(hold.commit), out)
	}
}

// see returns b's view of the first stage, which a machine that isn't doing the
// checking can only get through the remote.
func (f *fixture) see() StageSnapshot {
	f.t.Helper()
	s, err := f.Snapshot(context.Background(), "main")
	if err != nil {
		f.t.Fatal(err)
	}
	return s.Stages[0]
}

func TestOthersSeeACheckRunning(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		a.push("x")
		a.push("y")
		target := a.git("rev-parse", "main")
		if s := a.see(); s.State != "waiting" || s.Behind != 2 || s.Checks[0].State != "waiting" {
			t.Errorf("before the check: %+v", s)
		}
		hold := holdBackend{b.backend, target, make(chan struct{}, 1), make(chan struct{})}
		b.backend = hold
		stop := b.watch()
		eventually(t, "the check shows as running", func() bool {
			s := a.see()
			return s.State == "checking" && s.Checks[0].State == "running" && s.Checks[0].Started != nil
		})
		a.push("z") // arrives too late for this batch
		if s := a.see(); s.State != "checking" || s.Target != target || s.Behind != 3 {
			t.Errorf("with a newer commit waiting: %+v", s)
		}
		// Stopping has to take back the claim that something is being checked.
		stop()
		if s := a.see(); s.State != "waiting" {
			t.Errorf("after stopping: %+v", s)
		}
		close(hold.release)
		stop = b.watch()
		eventually(t, "everything is verified", func() bool { return a.see().State == "passed" })
		stop()
	}, a, b)
}

func TestOthersSeeWhatBroke(t *testing.T) {
	a, _, hold, stop := watchHeldSearch(t)
	eventually(t, "the search shows", func() bool {
		s := a.see()
		return s.State == "failed" && s.Checks[0].State == "failed" && len(s.Searches) == 1 && s.Searches[0].Answer == ""
	})
	close(hold.release)
	eventually(t, "the culprit shows", func() bool {
		s := a.see()
		return len(s.Searches) == 1 && s.Searches[0].Culprit == hold.commit
	})
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "fix")
	a.git("push", "-q", "origin", "main")
	eventually(t, "the fix clears it", func() bool { s := a.see(); return s.State == "passed" && len(s.Searches) == 0 })
	stop()
}

func TestTimingsAreSharedAndOutliveTheProcess(t *testing.T) {
	a, b := timedMachines(t)
	a.believesAnyone()
	run := func() {
		t.Helper()
		again := newTrib(b.repo, b.backend, b.out) // knows only what was published
		if err := again.Run(context.Background(), "main", ""); err != nil && !errors.Is(err, ErrChecksFailed) {
			t.Fatal(err)
		}
	}
	run()
	a.push("broken")
	run()
	a.git("rm", "-q", "broken")
	if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "fix"}); err != nil {
		t.Fatal(err)
	}
	a.git("push", "-q", "origin", "main")
	run() // has evidence, so there is nothing to time
	var got []string
	for _, timing := range a.see().Timings {
		if len(timing.Checks) != 1 || timing.Checks[0].Seconds <= 0 {
			t.Errorf("bad timing: %+v", timing)
			continue
		}
		got = append(got, timing.By+" "+a.git("log", "-1", "--format=%s", timing.Commit)+" "+string(timing.Checks[0].State))
	}
	slices.Sort(got) // commit times are only good to a second
	if want := []string{"commit fix passed", "run broken failed", "run first passed"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

}

func TestStageTimingsAreItsOwnAndRecent(t *testing.T) {
	at := time.Now()
	var old []Timing
	for i := range keepTimings + 5 {
		old = append(old, Timing{Commit: "old", Time: at.Add(-time.Duration(i+1) * time.Hour), Checks: []CheckTime{{"a", "passed", 1}}})
	}
	got := stageTimings(Stage{Checks: []string{"a"}}, old, []Timing{
		{Commit: "new", Time: at, Checks: []CheckTime{{"a", "passed", 1}, {"b", "passed", 1}}},
		{Commit: "other stage", Time: at, Checks: []CheckTime{{"b", "passed", 1}}},
	})
	if len(got) != keepTimings || got[0].Commit != "new" || len(got[0].Checks) != 1 || got[1].Commit != "old" {
		t.Errorf("got %+v", got)
	}
}

func TestHistoryTitlesAMergeByWhatItDid(t *testing.T) {
	f := newFixture(t)
	f.git("checkout", "-q", "-b", "side")
	f.write("a", "")
	f.git("commit", "-q", "-m", "inside", "-m", "some body")
	f.git("checkout", "-q", "main")
	f.git("merge", "-q", "--no-ff", "-m", "Merge pull request #1 from side", "-m", "Add a", "side")
	f.write("b", "")
	f.git("commit", "-q", "-m", "add b", "-m", "Not this line")
	history, err := f.repo.history("main", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, c := range history {
		titles = append(titles, c.Title)
	}
	if got := strings.Join(titles, ", "); got != "add b, Add a, first" {
		t.Errorf("got %s", got)
	}
}

func TestReportsThatStopOrGoOutOfDate(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	publish := func(r Report) {
		t.Helper()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.repo.publish(context.Background(), protocol.Live+"fast", string(data), false); err != nil {
			t.Fatal(err)
		}
	}
	for want, r := range map[StageState]Report{
		"checking": {Target: head, State: "checking", Updated: time.Now()},
		"quiet":    {Target: head, State: "checking", Updated: time.Now().Add(-time.Hour)},
		"failed":   {Target: head, State: "failed", Updated: time.Now().Add(-time.Hour)},
		"stuck":    {Target: head, State: "checking", Error: "disk full", Updated: time.Now()},
		"waiting":  {Target: strings.Repeat("a", 40), State: "failed", Updated: time.Now()}, // not in this repository
	} {
		publish(r)
		if got := f.see().State; got != want {
			t.Errorf("%+v shows as %s, want %s", r, got, want)
		}
	}
}

func TestParseTrailers(t *testing.T) {
	message := "title\n\nTrib-Evidence: test passed key=aa run=1s failed=2 on=linux/arm64 muted=a:b,:c new=field\n\nmiddle\n" +
		"Trib-Evidence: lint failed key=bb\nTrib-Evidence: junk\nTrib-Evidence: vet passed key=cc\n"
	want := []evidence{{"test", "aa", time.Second, 2, "linux/arm64", []string{"a:b", ":c"}}, {check: "vet", key: "cc"}}
	if got := parseTrailers(message); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCommitGoesOnWhereItStopped(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	f.write("trib.yaml", "checks:\n  good: echo ran >>"+f.log+"\n  held: test -e "+f.log+".ok\n"+
		"stages:\n  - {name: fast, checks: [good, held]}\n")
	if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", "first"}); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("err = %v, want ErrChecksFailed", err)
	}
	if f.git("rev-parse", "HEAD") != head || f.runs() != 1 {
		t.Fatalf("committed, or good ran %d times", f.runs())
	}
	os.WriteFile(f.log+".ok", nil, 0o644)
	// Another process knows only what the repository says.
	again := newTrib(f.repo, f.backend, f.out)
	if err := again.Commit(context.Background(), CommitOptions{}, []string{"-m", "second"}); err != nil {
		t.Fatal(err)
	}
	if f.runs() != 1 {
		t.Errorf("good ran %d times for the same files, want 1", f.runs())
	}
	if got := len(parseTrailers(f.git("log", "-1", "--format=%B"))); got != 2 {
		t.Errorf("the commit has evidence of %d checks, want 2", got)
	}
}

// A stage can fail because of something outside the repository, and then no commit may
// come that has it verified again.
func TestVerifiesAgainWhatNothingInTheRepositoryBroke(t *testing.T) {
	for _, tt := range []struct {
		name  string
		adds  string // a file that the last commit adds
		again bool
	}{{"outside", "other", true}, {"a commit", "broken", false}} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			down := filepath.Join(t.TempDir(), "down")
			f.write("trib.yaml", "checks:\n  good: echo ran >> "+f.log+"; test ! -e broken && test ! -e "+down+"\nstages:\n  - name: fast\n    checks: [good]\n")
			f.git("commit", "-q", "-m", "needs a service")
			if err := f.run(); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"one", tt.adds} {
				f.write(name, "")
				f.git("commit", "-q", "-m", name)
			}
			if tt.again {
				if err := os.WriteFile(down, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			step := func() error {
				_, err := f.step(context.Background(), "main", "main", "fast", false)
				f.searches.wg.Wait()
				return err
			}
			if err := step(); !errors.Is(err, ErrChecksFailed) {
				t.Fatalf("err = %v, want ErrChecksFailed", err)
			}
			os.Remove(down)
			before := f.runs()
			if err := step(); err != nil || f.runs() != before {
				t.Fatalf("it was verified again at once: %v", err)
			}
			f.retry.lastFailure = f.retry.lastFailure.Add(-recheckAfter)
			if err := step(); err != nil {
				t.Fatal(err)
			}
			if tt.again {
				f.wantTag("main")
			} else if f.runs() != before {
				t.Error("it was verified again, though it is known what broke it")
			}
		})
	}
}

func TestFetchSharesOnlyNewerWork(t *testing.T) {
	a, b := twoMachines(t)
	ctx := t.Context()
	waiting := time.Now().Add(-time.Second)
	if err := b.repo.fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	last, _ := fetched.Load(b.repo.Dir)
	started := last.(completedFetch).started
	before := gitRuns(b.repo.Dir)
	if err := b.repo.fetchSince(ctx, "main", waiting); err != nil || gitRuns(b.repo.Dir) != before {
		t.Fatalf("queued caller fetched again: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := b.repo.fetchSince(cancelled, "main", waiting); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter got %v", err)
	}
	a.push("new")
	if err := b.repo.fetchSince(ctx, "main", started); err != nil {
		t.Fatal(err)
	}
	if b.git("rev-parse", remoteBranchRef("main")) != a.git("rev-parse", "HEAD") {
		t.Fatal("reused a fetch that could have missed the push")
	}
	if err := b.repo.fetchSince(ctx, "missing", waiting); err == nil {
		t.Fatal("main satisfied a request for another branch")
	}
	if b.repo.fetchedWithin(time.Minute) {
		t.Fatal("failed fetch left an earlier result available for reuse")
	}
}

func TestSnapshotPreservesFetchHead(t *testing.T) {
	a, b := twoMachines(t)
	cmd := exec.Command("git", "fetch", "origin", "main") // bypass the fixture fetch cache
	cmd.Dir = b.repo.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fetch: %v: %s", err, out)
	}
	before := b.git("rev-parse", "FETCH_HEAD")
	a.push("new")
	s, err := b.Snapshot(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Commits[0].SHA; got != a.git("rev-parse", "HEAD") {
		t.Fatalf("snapshot did not fetch new main, got %s", got)
	}
	if got := b.git("rev-parse", "FETCH_HEAD"); got != before {
		t.Errorf("snapshot changed FETCH_HEAD from %s to %s", before, got)
	}
}

func TestQuotedSimulationOrigin(t *testing.T) {
	// Git quotes paths containing the # in numbered simulation subtests.
	config := "[remote \"origin\"]\n\turl = \"/tmp/TestSimulation#00/remote.git\"\n"
	if got := fixtureOrigin(config); got != "/tmp/TestSimulation#00/remote.git" {
		t.Fatalf("quoted origin: %q", got)
	}
}

func TestUnchangedFetchNeedsNoTransport(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.repo.fetch(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	// Observe the actual arguments to the fixture shortcut without replacing
	// the package-wide Git runner while other tests are running.
	args := []string{"--quiet", "--no-tags", "--no-write-fetch-head", "--prune", "origin", "+refs/heads/main:refs/remotes/origin/main"}
	if reports, _, ok := toFetch(b.repo, args); !ok || len(reports) != 0 {
		t.Fatal("unchanged fetch went to Git")
	}
	a.push("new")
	if _, _, ok := toFetch(b.repo, args); ok {
		t.Fatal("missed a new commit")
	}
}
