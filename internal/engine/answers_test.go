package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestAnswersAreWhatGitWouldSay changes a repository in every way that trib and people
// do, and asks the same after each, as git and from memory.
func TestAnswersAreWhatGitWouldSay(t *testing.T) {
	a, b := twoMachines(t)
	first := a.git("rev-parse", "main")
	questions := [][]string{
		{"rev-parse", "--verify", "--end-of-options", "main^{commit}"},
		{"rev-parse", "--verify", "HEAD^{tree}"},
		{"rev-parse", "--verify", "same^{commit}"},
		{"rev-parse", "--verify", "origin/HEAD"},
		{"cat-file", "blob", "origin/main:trib.yaml"},
		{"cat-file", "blob", "main:x"},
		{"cat-file", "blob", "HEAD:missing"},
		{"cat-file", "blob", "main^{tree}:trib.yaml"},
		{"rev-parse", "--verify", "main~1^{commit}"},
		{"log", "--max-count=5", "--format=%H %s"},
		{"log", "--format=%H", first + "..origin/main"},
		{"rev-list", "--count", "--first-parent", "main"},
		{"rev-list", "--first-parent", first + "..main", "--", ":(top,exclude,glob)*.yaml"},
		{"rev-list", "--first-parent", first + "..origin/main", "--", "x"},
		{"merge-base", "--is-ancestor", "origin/main", "main"},
		{"merge-base", "--is-ancestor", "main", first},
		{"ls-tree", "-r", "--name-only", "HEAD"},
		{"for-each-ref", "--format=%(objectname) %(objecttype)", "refs/tags/same"},
		{"for-each-ref", "--no-merged=" + first, "--format=%(refname) %(subject)", "refs/heads/"},
		{"remote"},
		{"config", "--get", "remote.origin.url"},
	}
	compare := func(after string) {
		t.Helper()
		for _, q := range questions {
			want, wantErr := a.repo.run(q...)
			for range 2 { // the second time from memory
				got, gotErr := a.repo.git(q...)
				if got != want || (gotErr == nil) != (wantErr == nil) || exitCode(gotErr) != exitCode(wantErr) {
					t.Errorf("after %s, git %s = %q, %v, want %q, %v", after, strings.Join(q, " "), got, gotErr, want, wantErr)
				}
			}
		}
		got, err := a.repo.listRefs("refs")
		if err != nil {
			t.Fatal(err)
		}
		if want := a.git("for-each-ref", "--format=%(objectname) %(refname)"); strings.TrimSpace(got) != want {
			t.Errorf("after %s, refs are\n%swant\n%s", after, got, want)
		}
	}
	run := func(args ...string) { // not through trib, as someone else would
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = a.repo.Dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	do := func(args ...string) {
		t.Helper()
		run(args...)
		compare("git " + strings.Join(args, " "))
	}
	compare("nothing")
	a.write("x", "")
	run("commit", "-q", "-m", "x")
	do("branch", "same")
	do("tag", "same", first) // git prefers the tag
	do("push", "-q", "origin", "main")
	do("pack-refs", "--all")
	run("tag", "-f", "-a", "-m", "note", "same", "main")
	do("pack-refs", "--all")
	do("tag", "-d", "same")
	do("repack", "-a", "-d", "-q") // now nothing has a file of its own
	run("switch", "-q", "-c", "deep/er")
	do("commit", "-q", "--amend", "-m", "other")
	do("update-ref", "-d", "refs/heads/same")
	b.git("switch", "-q", "-c", "theirs")
	b.git("commit", "-q", "--allow-empty", "-m", "theirs")
	b.git("push", "-q", "origin", "theirs:main", "--force")
	run("fetch", "-q", "origin")
	do("remote", "set-head", "origin", "main")
	do("switch", "-q", "--detach", first)
	do("fetch", "-q", "--depth=1", "origin", "main")
	run("fetch", "-q", "--unshallow", "origin", "main")
	do("remote", "set-url", "origin", "elsewhere")
}

func TestCount(t *testing.T) {
	f := newFixture(t)
	f.git("switch", "-q", "-c", "side")
	f.git("commit", "-q", "--allow-empty", "-m", "side 1")
	f.git("commit", "-q", "--allow-empty", "-m", "side 2")
	f.git("switch", "-q", "main")
	f.git("commit", "-q", "--allow-empty", "-m", "second")
	f.git("merge", "-q", "--no-ff", "-m", "merge", "side")
	all := strings.Fields(f.git("rev-list", "main"))
	for _, from := range append(all, "") {
		for _, to := range all {
			got, err := f.repo.count(from, to)
			if err != nil {
				t.Fatal(err)
			}
			span := to
			if from != "" {
				span = from + ".." + to
			}
			if want := f.git("rev-list", "--count", "--first-parent", span); want != fmt.Sprint(got) {
				t.Errorf("count(%q, %q) = %d, want %s", from, to, got, want)
			}
		}
	}
}

func TestAnswersAreRemembered(t *testing.T) {
	a, _ := twoMachines(t)
	ran := func(ask func()) int {
		before := gitRuns(a.repo.Dir)
		ask()
		return gitRuns(a.repo.Dir) - before
	}
	status := func() {
		if _, err := a.Snapshot(t.Context(), "main"); err != nil {
			t.Fatal(err)
		}
	}
	first := ran(status)
	if again := ran(status); first == 0 || again > 1 {
		t.Errorf("ran git %d times and then %d, want no more than a fetch", first, again)
	}
	if _, err := a.repo.commit("nowhere"); err == nil {
		t.Fatal("found a commit that isn't there")
	}
	a.git("branch", "nowhere")
	if _, err := a.repo.commit("nowhere"); err != nil {
		t.Error("an error was remembered: ", errors.Unwrap(err))
	}
}

func TestReportsAreStoredLikeGitWould(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		dir := t.TempDir()
		r := Repo{Dir: dir}
		if _, err := r.run("init", "-q", "--object-format="+format); err != nil {
			t.Fatal(err)
		}
		for _, report := range []string{"", "{}", "fifteen letters", "sixteen letters!", strings.Repeat("a", 256), strings.Repeat("b", 257), strings.Repeat("long ", 9999) + "\n"} {
			ctx := context.Background()
			got, err := r.addReport(ctx, report)
			if err != nil {
				t.Fatalf("%s: %v", format, err)
			}
			blob, err := r.commands().Input(ctx, report, "hash-object", "-w", "--stdin")
			if err != nil {
				t.Fatal(err)
			}
			tree, err := r.commands().Input(ctx, "100644 blob "+blob+"\t"+reportFile+"\n", "mktree")
			if err != nil {
				t.Fatal(err)
			}
			if kept, err := r.run("rev-parse", got+"^{commit}", got+"^{tree}"); err != nil || kept != got+"\n"+tree {
				t.Errorf("%s: stored %q (%v), want a commit with tree %s", format, kept, err, tree)
			}
		}
		if out, err := r.run("fsck", "--strict", "--no-dangling"); err != nil || out != "" {
			t.Errorf("%s: %s %v", format, out, err)
		}
	}
}

func TestResolveLiveAndSnapshotRevisions(t *testing.T) {
	f := newFixture(t)
	old := f.git("rev-parse", "HEAD")
	refs, ok := f.repo.refs()
	if !ok {
		t.Fatal("missing snapshot")
	}
	frozen := f.repo
	frozen.view = &refs
	f.git("tag", "-a", "-m", "annotated", "old")
	tag := f.git("rev-parse", "old")
	f.git("commit", "--allow-empty", "-qm", "next")
	next := f.git("rev-parse", "HEAD")
	for _, name := range []string{"HEAD", "refs/heads/main"} {
		for _, tc := range []struct {
			repo Repo
			want string
		}{{frozen, old}, {f.repo, next}} {
			if got, err := tc.repo.commit(name); err != nil || got != tc.want {
				t.Errorf("%s = %s, %v, want %s", name, got, err, tc.want)
			}
		}
	}
	if got, err := f.repo.commit(tag); err != nil || got != old {
		t.Errorf("annotated tag = %s, %v, want %s", got, err, old)
	}
	if _, err := f.repo.commit(f.git("rev-parse", "HEAD^{tree}")); err == nil {
		t.Error("accepted a tree as a commit")
	}
}

func TestEvidenceLineNeedsCompleteFirstParents(t *testing.T) {
	f := newFixture(t)
	base := f.git("rev-parse", "HEAD")
	side := f.git("commit-tree", base+"^{tree}", "-p", base, "-m", "side")
	main := f.more("main")
	merge := f.git("commit-tree", base+"^{tree}", "-p", main, "-p", side, "-m", "merge")
	past, err := f.repo.past(merge)
	if err != nil {
		t.Fatal(err)
	}
	check := func(tip string, past []*pastCommit, wantCalls int) {
		t.Helper()
		want := strings.Fields(f.git("rev-list", "--first-parent", "--end-of-options", tip))
		before := gitRuns(f.repo.Dir)
		got, err := f.repo.evidenceLine(tip, past)
		if calls := gitRuns(f.repo.Dir) - before; err != nil || !slices.Equal(got, want) || calls != wantCalls {
			t.Fatalf("line %v (%v), %d commands, want %v and %d commands", got, err, calls, want, wantCalls)
		}
	}
	check(merge, past, 0)
	check(side, past, 0)
	check(merge, past[:1], 1)
	check(f.more("later"), past, 1)
}
