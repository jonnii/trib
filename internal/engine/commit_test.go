package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestCommitSkipsOnlyForOneHotfix(t *testing.T) {
	f := newFixture(t)
	f.write("broken", "first")
	args := []string{"-m", "hotfix"}
	if err := f.Commit(t.Context(), CommitOptions{Skip: "good"}, args); err == nil || !strings.Contains(err.Error(), "-why") {
		t.Fatalf("missing reason: %v", err)
	}
	if err := f.Commit(t.Context(), CommitOptions{Skip: "good", Why: "service\n down"}, args); err != nil {
		t.Fatal(err)
	}
	if message := f.git("log", "-1", "--format=%B"); !strings.Contains(message, "Trib-Skip: good\nTrib-Skip-Reason: service down") {
		t.Fatal(message)
	}
	f.write("broken", "second")
	if err := f.Commit(t.Context(), CommitOptions{}, []string{"-m", "ordinary"}); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("next commit: %v", err)
	}
}

func TestMergeHeadIsLocalToWorktree(t *testing.T) {
	f := newFixture(t)
	other := Repo{Dir: t.TempDir()}
	f.git("worktree", "add", "--detach", other.Dir, "HEAD")
	head := f.more("change")
	before := gitRuns(f.repo.Dir)
	if got := f.repo.mergeHead(); got != "" || gitRuns(f.repo.Dir) != before {
		t.Fatalf("expected no merge without running Git, got %q", got)
	}
	if _, err := other.git("merge", "--no-ff", "--no-commit", head); err != nil {
		t.Fatal(err)
	}
	if got := other.mergeHead(); got != head {
		t.Fatalf("linked worktree merge head %q, want %q", got, head)
	}
	if got := f.repo.mergeHead(); got != "" {
		t.Fatalf("unexpected merge in original worktree: %q", got)
	}
	if _, err := other.git("merge", "--abort"); err != nil {
		t.Fatal(err)
	}
	if got := other.mergeHead(); got != "" {
		t.Fatalf("merge head after abort: %q", got)
	}
}
