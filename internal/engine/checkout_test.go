package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Whenever a job is stopped, others can still use the repository.
func TestAStoppedJobLeavesNoHalfCheckout(t *testing.T) {
	f := newFixture(t)
	job := Job{Check: "good", Command: "true", Commit: f.git("rev-parse", "HEAD")}
	for after := range 20 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(after)*time.Millisecond)
		f.backend.Run(ctx, job, io.Discard)
		cancel()
		left, err := os.ReadDir(filepath.Join(f.repo.Dir, ".git", "worktrees"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(left) > 0 {
			t.Fatalf("stopped after %d ms, it left %s", after, left[0].Name())
		}
	}
}
