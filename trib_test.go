package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "commit" {
		main() // a test has started this to run the checks of a commit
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
	os.Setenv("XDG_CACHE_HOME", cache)
	os.Setenv("PATH", testAdapter(cache)+":"+os.Getenv("PATH"))
	os.Setenv(adapter.PrivatePrefix+"SECRET", "hush")
	runGit = simulated(skipFetches(runGit))
	debug.SetGCPercent(400) // there is little to collect, and the processors have enough to do
	code := m.Run()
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

// skipFetches leaves out a fetch that has nothing to bring, which is most of them when
// something polls many times a second. It takes a look at both sides to know that.
func skipFetches(run func(*exec.Cmd) error) func(*exec.Cmd) error {
	return func(cmd *exec.Cmd) error {
		n, _ := gitRan.LoadOrStore(cmd.Dir, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
		here, args := Repo{cmd.Dir}, cmd.Args[2:]
		switch cmd.Args[1] {
		case "fetch":
			if reports, there, ok := toFetch(here, args); ok && (len(reports) == 0 || again(here, "fetch") && copyReports(there, here, reports)) {
				return nil
			}
		case "push":
			if report, there, ok := toPush(here, args); ok && again(here, "push") && copyReports(here, there, report) {
				return nil
			}
		}
		return run(cmd)
	}
}

// Reports are most of what trib pushes and fetches, and git starts about eight programs
// for each. So the first time a test pushes one, or fetches some, it is with git, and after
// that they are copied, as long as nothing else has to come along.

var hadReports sync.Map

func again(r Repo, command string) bool {
	_, before := hadReports.LoadOrStore(command+" "+r.Dir, true)
	return before
}

// toPush returns the report that a push brings to the remote, by ref, if that is all.
func toPush(r Repo, args []string) (report map[string]string, there Repo, ok bool) {
	if len(args) != 5 || !slices.Equal(args[:4], []string{"--quiet", "--no-verify", "--force", "origin"}) {
		return nil, there, false
	}
	id, ref, _ := strings.Cut(args[4], ":")
	config, _ := r.shared("config")
	url := originURL.FindStringSubmatch(config)
	if url == nil || !isReport(ref) {
		return nil, there, false
	}
	if _, err := os.Stat(filepath.Join(url[1], "hooks")); err == nil {
		return nil, there, false // one could refuse it
	}
	return map[string]string{ref: id}, Repo{url[1]}, true
}

func isReport(ref string) bool {
	return strings.HasPrefix(ref, liveRefs) || strings.HasPrefix(ref, queueRefs) || strings.HasPrefix(ref, promoteRefs)
}

// copyReports does what git would to bring reports to another repository. It reports false
// if it can't, and then git still can.
func copyReports(from, to Repo, reports map[string]string) bool {
	for ref, id := range reports {
		_, commit, ok := from.object(id)
		if !ok {
			return false
		}
		tree := strings.TrimPrefix(strings.SplitN(string(commit), "\n", 2)[0], "tree ")
		_, entry, ok := from.object(tree)
		start := len("100644 " + reportFile + "\x00")
		if !ok || len(entry) != start+len(id)/2 {
			return false
		}
		for _, id := range []string{fmt.Sprintf("%x", entry[start:]), tree, id} {
			if !copyObject(from, to, id) {
				return false
			}
		}
		if !setRef(to, ref, id) {
			return false
		}
	}
	return true
}

func copyObject(from, to Repo, id string) bool {
	source, _ := from.gitDirs()
	target, ok := to.gitDirs()
	if !ok {
		return false
	}
	name := filepath.Join("objects", id[:2], id[2:])
	at := filepath.Join(target[1], name)
	if _, err := os.Stat(at); err == nil {
		return true
	}
	// Another name for the same file will do, since objects never change.
	os.MkdirAll(filepath.Dir(at), 0o755)
	err := os.Link(filepath.Join(source[1], name), at)
	return err == nil || errors.Is(err, os.ErrExist)
}

// setRef takes the lock that git does.
func setRef(r Repo, ref, id string) bool {
	dirs, _ := r.gitDirs()
	at := filepath.Join(dirs[1], ref)
	os.MkdirAll(filepath.Dir(at), 0o755)
	lock, err := os.OpenFile(at+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return false
	}
	_, err = lock.WriteString(id + "\n")
	if err := errors.Join(err, lock.Close()); err != nil {
		os.Remove(at + ".lock")
		return false
	}
	return os.Rename(at+".lock", at) == nil
}

var originURL = regexp.MustCompile(`(?m)^\[remote "origin"\]\n\turl = (/.*)$`)

// toFetch returns the reports that a fetch would bring from the remote, by ref, if that is
// all. It only knows some ways to fetch.
func toFetch(r Repo, args []string) (reports map[string]string, remote Repo, ok bool) {
	reports = map[string]string{}
	prune, tags := false, true
	for len(args) > 0 && args[0] != "origin" {
		switch args[0] {
		case "-q", "--quiet":
		case "--no-tags":
			tags = false
		case "--prune":
			prune = true
		default:
			return nil, remote, false
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return nil, remote, false
	}
	specs := args[1:]
	if slices.Contains(specs, "tag") {
		return nil, remote, false
	}
	if len(specs) == 0 {
		specs = []string{"refs/heads/*"}
	}
	config, _ := r.shared("config")
	url := originURL.FindStringSubmatch(config)
	if url == nil {
		return nil, remote, false
	}
	here, ok := r.refs()
	if !ok {
		return nil, remote, false
	}
	remote = Repo{url[1]}
	there, ok := remote.refs()
	if !ok {
		return nil, remote, false
	}
	for _, spec := range specs {
		from, to, copies := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		if !strings.HasPrefix(from, "refs/") {
			from = "refs/heads/" + from
		}
		from, all := strings.CutSuffix(from, "*")
		to = strings.TrimSuffix(to, "*")
		found := false
		for name := range there {
			rest, ok := strings.CutPrefix(name, from)
			if !ok || !all && rest != "" {
				continue
			}
			found = true
			if copies && here.id(to+rest) != there.id(name) {
				if to+rest == name && isReport(name) {
					reports[name] = there.id(name)
					continue
				}
				return nil, remote, false
			}
			// Git updates its usual copy of a branch too, wherever it was asked to put it.
			if branch, ok := strings.CutPrefix(name, "refs/heads/"); ok && here.id("refs/remotes/origin/"+branch) != there.id(name) {
				return nil, remote, false
			}
		}
		if !found && !all {
			return nil, remote, false // which is an error
		}
		for name := range here {
			if rest, ok := strings.CutPrefix(name, to); ok && prune && copies && all && there[from+rest] == "" {
				return nil, remote, false
			}
		}
	}
	for name := range there {
		if tags && strings.HasPrefix(name, "refs/tags/") && here[name] == "" {
			return nil, remote, false
		}
	}
	return reports, remote, true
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
	repo := Repo{t.TempDir()}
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
		if _, err := (Repo{dir}).run(args...); err != nil {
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
	if err := f.run(); !errors.Is(err, errChecksFailed) {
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

// twoMachines returns two clones of one remote, with a commit already pushed.
func twoMachines(t *testing.T) (a, b *fixture) {
	t.Helper()
	a = newFixture(t)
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
	repo, out := Repo{dir}, &bytes.Buffer{}
	b = &fixture{newTrib(repo, newLocal(repo, 2), out), t, out, a.log}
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
		if err := b.Status(context.Background(), "main"); err != nil {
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

// watch runs Watch until the returned function is called.
func (f *fixture) watch() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- f.Watch(ctx, "main", "", 20*time.Millisecond, true) }()
	return func() {
		f.t.Helper()
		cancel()
		if err := <-done; err != nil {
			f.t.Errorf("Watch returned %v", err)
		}
	}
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
	commit, err := Repo{f.git("remote", "get-url", "origin")}.ref(ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return commit
}

// remote runs git in the remote.
func (f *fixture) remote(args ...string) string {
	f.t.Helper()
	out, err := Repo{f.git("remote", "get-url", "origin")}.git(args...)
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
}

func TestWatchRecoversWithoutRepeatingChecks(t *testing.T) {
	a, b := twoMachines(t)
	remote := a.git("remote", "get-url", "origin")
	hook := filepath.Join(remote, "hooks", "pre-receive")
	os.MkdirAll(filepath.Dir(hook), 0o755)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho x >> tries\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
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
	if err := f.Commit(context.Background(), "", []string{"-m", "add a"}); err != nil {
		t.Fatal(err)
	}
	if f.runs() != 1 {
		t.Fatalf("check ran %d times, want 1", f.runs())
	}
	// Rewording keeps the files, so the evidence still holds.
	f.git("commit", "-q", "--amend", "-m", "reworded\n\n"+f.git("log", "-1", "--format=%B")+"\n\nmore text")
	if err := f.Status(context.Background(), "main"); err != nil {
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
	if err := f.Commit(context.Background(), "", []string{"-m", "bad"}); !errors.Is(err, errChecksFailed) {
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
	if err := f.run(); !errors.Is(err, errChecksFailed) {
		f.t.Fatalf("err = %v, want errChecksFailed", err)
	}
	return f.out.String()
}

func TestChecksRunAsAnotherUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	f := newFixture(t)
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
	if err := f.run(); !errors.Is(err, errChecksFailed) {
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
		if err := f.run(); !errors.Is(err, errChecksFailed) {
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
	time.Sleep(300 * time.Millisecond)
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
	a, b := twoMachines(t)
	run := func() {
		t.Helper()
		again := newTrib(b.repo, b.backend, b.out) // knows only what was published
		if err := again.Run(context.Background(), "main", ""); err != nil && !errors.Is(err, errChecksFailed) {
			t.Fatal(err)
		}
	}
	run()
	a.push("broken")
	run()
	a.git("rm", "-q", "broken")
	if err := a.Commit(context.Background(), "", []string{"-m", "fix"}); err != nil {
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
		got = append(got, timing.By+" "+a.git("log", "-1", "--format=%s", timing.Commit)+" "+timing.Checks[0].State)
	}
	slices.Sort(got) // commit times are only good to a second
	if want := []string{"commit fix passed", "run broken failed", "run first passed"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	a.out.Reset()
	if err := a.Times(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if out := a.out.String(); !strings.Contains(out, " failed") || !strings.Contains(out, "fixed by") || strings.Count(out, "\n") != 8 {
		t.Errorf("got:\n%s", out)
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
		if err := f.repo.publish(context.Background(), liveRefs+"fast", string(data), false); err != nil {
			t.Fatal(err)
		}
	}
	for want, r := range map[string]Report{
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

func TestPageIsOnlyForThisMachine(t *testing.T) {
	f := newFixture(t)
	for _, addr := range []string{":0", "0.0.0.0:0", "192.168.1.2:0", "example.com:0"} {
		if err := f.Serve(context.Background(), "main", addr, ""); err == nil {
			t.Errorf("served on %s without a login", addr)
		}
		if err := f.Serve(context.Background(), "main", addr, "guessable"); err == nil {
			t.Errorf("served on %s with a short password", addr)
		}
	}
	h := f.handler(context.Background(), "main", "")
	get := func(method, host, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get("GET", "attacker.example:7337", "/status.json"); w.Code != 403 {
		t.Errorf("answered another site's name with %d", w.Code)
	}
	if w := get("POST", "localhost:7337", "/status.json"); w.Code != 405 {
		t.Errorf("answered a POST with %d", w.Code)
	}
	if w := get("GET", "127.0.0.1:7337", "/"); w.Code != 200 || !strings.Contains(w.Body.String(), "page.js") {
		t.Errorf("no page: %d", w.Code)
	}
	var s Snapshot
	if err := json.NewDecoder(get("GET", "localhost:7337", "/status.json").Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	if len(s.Commits) != 1 || s.Stages[0].State != "waiting" {
		t.Errorf("got %+v", s)
	}
}

func TestPageNeedsThePassword(t *testing.T) {
	f := newFixture(t)
	const password = "a long enough password"
	h := f.handler(context.Background(), "main", password)
	for given, want := range map[string]int{"": 401, "wrong": 401, password + "x": 401, password: 200} {
		for _, path := range []string{"/", "/page.js", "/status.json"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Host = "trib.example.com"
			if given != "" {
				r.SetBasicAuth("anyone", given)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("%s with password %q: got %d, want %d", path, given, w.Code, want)
			}
			if want == 401 && strings.TrimSpace(w.Body.String()) != "wrong or missing password" {
				t.Errorf("%s told a stranger %q", path, w.Body)
			}
		}
	}
}

func TestParseTrailers(t *testing.T) {
	message := "title\n\nTrib-Evidence: test passed key=aa run=1s new=field\n\nmiddle\n" +
		"Trib-Evidence: lint failed key=bb\nTrib-Evidence: junk\nTrib-Evidence: vet passed key=cc\n"
	want := []evidence{{"test", "aa", time.Second}, {"vet", "cc", 0}}
	if got := parseTrailers(message); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestConfigRejectsMistakes(t *testing.T) {
	for name, data := range map[string]string{
		"empty":              "",
		"no stages":          "checks: {a: b}",
		"stage no checks":    "stages: [{name: fast}]",
		"unknown check":      "checks: {a: b}\nstages: [{name: fast, checks: [c]}]",
		"unknown field":      "checks: {a: b}\nstages: [{name: fast, checks: [a], tga: x}]",
		"name with space":    "checks: {a b: c}\nstages: [{name: fast, checks: [a b]}]",
		"empty command":      "checks: {a: \"\"}\nstages: [{name: fast, checks: [a]}]",
		"environment first":  "checks: {a: b}\nstages: [{name: x, checks: [a], environment: \"https://a.example\"}]",
		"environment no URL": "checks: {a: b}\nstages: [{name: x, checks: [a]}, {name: y, checks: [a], environment: staging}]",
		"unknown in check":   "checks: {a: {run: b, file: [c]}}\nstages: [{name: fast, checks: [a]}]",
		"files, no command":  "checks: {a: {files: [c]}}\nstages: [{name: fast, checks: [a]}]",
		"no files":           "checks: {a: {run: b, files: []}}\nstages: [{name: fast, checks: [a]}]",
		"absolute files":     "checks: {a: {run: b, files: [/c]}}\nstages: [{name: fast, checks: [a]}]",
		"files outside":      "checks: {a: {run: b, files: [c, \"!../d\"]}}\nstages: [{name: fast, checks: [a]}]",
		"adapter is a path":  "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nadapters: {stacks: ../x}",
		"unknown event":      "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nhooks: {boom: x}",
		"hook is a command":  "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nhooks: {broken: rm -rf}",
		"unknown adapter":    "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nadapters: {deployment: github}",
		"duplicate stage":    "checks: {a: b}\nstages: [{name: x, checks: [a]}, {name: x, checks: [a]}]",
	} {
		if _, err := parseConfig([]byte(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCommitGoesOnWhereItStopped(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	f.write("trib.yaml", "checks:\n  good: echo ran >>"+f.log+"\n  held: test -e "+f.log+".ok\n"+
		"stages:\n  - {name: fast, checks: [good, held]}\n")
	if err := f.Commit(context.Background(), "", []string{"-m", "first"}); !errors.Is(err, errChecksFailed) {
		t.Fatalf("err = %v, want errChecksFailed", err)
	}
	if f.git("rev-parse", "HEAD") != head || f.runs() != 1 {
		t.Fatalf("committed, or good ran %d times", f.runs())
	}
	os.WriteFile(f.log+".ok", nil, 0o644)
	// Another process knows only what the repository says.
	again := newTrib(f.repo, f.backend, f.out)
	if err := again.Commit(context.Background(), "", []string{"-m", "second"}); err != nil {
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
			if err := step(); !errors.Is(err, errChecksFailed) {
				t.Fatalf("err = %v, want errChecksFailed", err)
			}
			os.Remove(down)
			before := f.runs()
			if err := step(); err != nil || f.runs() != before {
				t.Fatalf("it was verified again at once: %v", err)
			}
			f.since = f.since.Add(-recheckAfter)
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
