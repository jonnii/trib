package git

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRepositoryFromSubdirectory(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	r := Repository{Dir: root}
	if _, err := r.Run(ctx, "init", "-q", "-b", "topic/sub"); err != nil {
		t.Fatal(err)
	}
	r.Dir = filepath.Join(root, "sub")
	if err := os.Mkdir(r.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	top, err := r.TopLevel(ctx)
	want, _ := filepath.EvalSymlinks(root)
	if err != nil || top != want {
		t.Fatalf("top = %q, %v, want %q", top, err, want)
	}
	if got, err := r.CurrentBranch(ctx); err != nil || got != "topic/sub" {
		t.Fatalf("branch = %q, %v", got, err)
	}
	if _, err := r.WriteTree(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCommandOutputOnFailure(t *testing.T) {
	failure := errors.New("failed")
	r := Repository{Dir: t.TempDir(), Exec: func(cmd *exec.Cmd) error {
		if _, err := io.Copy(cmd.Stdout, cmd.Stdin); err != nil {
			t.Fatal(err)
		}
		return failure
	}}
	got, err := r.Input(t.Context(), "conflict\x00path\n", "merge-tree")
	if !errors.Is(err, failure) || got != "conflict\x00path" {
		t.Fatalf("got %q, %v", got, err)
	}
}
