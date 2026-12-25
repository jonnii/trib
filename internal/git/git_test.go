package git

import (
	"errors"
	"io"
	"maps"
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

func TestRemoteRefs(t *testing.T) {
	r := Repository{Dir: t.TempDir()}
	ctx := t.Context()
	if found, err := r.RemoteRefs(ctx, "missing"); len(found) != 0 || err != nil {
		t.Fatalf("empty: %v %v", found, err)
	}
	if _, err := r.Run(ctx, "init", "-q", "-b", "topic/sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(ctx, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "one", "--allow-empty"); err != nil {
		t.Fatal(err)
	}
	tip, err := r.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	marker := Ref("refs/trib/requests/main/topic/sub")
	want := map[Ref]CommitID{Branch("topic/sub"): CommitID(tip), marker: CommitID(tip)}
	check := func(expected bool) {
		t.Helper()
		got, err := r.RemoteRefs(ctx, ".", Branch("topic/sub"), marker)
		if err != nil || maps.Equal(got, want) != expected {
			t.Fatalf("found=%v, err=%v, expected=%v, refs=%v", got, err, expected, want)
		}
	}
	check(false)
	if _, err := r.Run(ctx, "update-ref", marker.String(), tip); err != nil {
		t.Fatal(err)
	}
	check(true)
	want[marker] = "different"
	check(false)
	if _, err := r.RemoteRefs(ctx, "./missing", marker); err == nil {
		t.Fatal("missing remote treated as a changed tip")
	}
}

func TestTreeFilesPackedAndMissing(t *testing.T) {
	ctx := t.Context()
	r := Repository{Dir: t.TempDir()}
	run := func(args ...string) string {
		t.Helper()
		out, err := r.Run(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run("init", "-qb", "main")
	if err := os.Mkdir(filepath.Join(r.Dir, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"empty": "", "nested/a b": "a\x00b\n\n", "last": "end\n"}
	for path, data := range want {
		if err := os.WriteFile(filepath.Join(r.Dir, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", ".")
	run("-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgSign=false", "commit", "-qm", "files")
	tree := run("rev-parse", "HEAD^{tree}")
	run("repack", "-adq")
	runs := 0
	r.Exec = func(cmd *exec.Cmd) error {
		runs++
		return cmd.Run()
	}
	got, err := r.TreeFiles(ctx, tree, []string{"empty", "missing", "nested", "nested/a b", "last"})
	if err != nil || !maps.Equal(got, want) || runs != 1 {
		t.Fatalf("files = %q, err = %v, Git calls = %d", got, err, runs)
	}
}
