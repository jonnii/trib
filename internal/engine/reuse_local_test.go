package engine

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalCommitsSharePass(t *testing.T) {
	f := newFixture(t)
	f.write("same", "contents")
	f.git("add", "same")
	staged, err := f.staging(CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	other := Repo{Dir: filepath.Join(t.TempDir(), "other")}
	f.git("worktree", "add", "--detach", other.Dir, "HEAD")
	budget := &checkBudget{dir: t.TempDir(), slots: 2}
	run := func(repo Repo, clean bool) error {
		backend := newLocal(repo, 1)
		backend.budget = budget
		client := newTrib(repo, backend, io.Discard)
		client.clean = clean
		trailers, err := client.checkStaged(t.Context(), staged, io.Discard, nil)
		if err == nil && (len(trailers) != 1 || !strings.Contains(trailers[0], "good passed")) {
			t.Errorf("missing evidence: %v", trailers)
		}
		return err
	}
	done := make(chan error, 2)
	for _, repo := range []Repo{other, f.repo} {
		go func() { done <- run(repo, false) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if n := f.runs(); n != 1 {
		t.Fatalf("ran %d times, want one", n)
	}
	if err := run(other, true); err != nil {
		t.Fatal(err)
	}
	if n := f.runs(); n != 2 {
		t.Fatalf("clean run reused evidence: %d", n)
	}
}

func TestCancelLocalClaim(t *testing.T) {
	f := newFixture(t)
	key := evidenceKey("tree", "command")
	lock, err := f.repo.claimCheck(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.repo.claimCheck(ctx, key); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
