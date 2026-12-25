package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefFilesLinkedWorktree(t *testing.T) {
	repo := Repository{Dir: t.TempDir()}
	run := func(args ...string) string {
		t.Helper()
		out, err := repo.Run(t.Context(), args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	commit := func() string {
		run("-c", "user.name=Tester", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "test")
		return run("rev-parse", "HEAD")
	}
	run("init", "-qb", "main")
	first := commit()
	run("tag", "old")
	run("pack-refs", "--all")
	second := commit()
	other := filepath.Join(t.TempDir(), "other")
	run("worktree", "add", "-q", "--detach", other, first)
	dirs, ok := (Repository{Dir: other}).Directories(t.Context())
	if !ok || dirs.Worktree == dirs.Common {
		t.Fatalf("linked directories = %+v, %v", dirs, ok)
	}
	all, ok := dirs.ReadRefs()
	if !ok || all["HEAD"] != first {
		t.Fatalf("linked HEAD = %v, %v", all, ok)
	}
	for name, want := range map[Ref]string{"refs/heads/main": second, "refs/tags/old": first, "refs/heads/missing": ""} {
		if got, ok := dirs.ReadRef(name); !ok || got != want || all[name.String()] != want {
			t.Errorf("%s single = %q, %v, snapshot = %q, want %q", name, got, ok, all[name.String()], want)
		}
	}
}

func TestRefFilesFallback(t *testing.T) {
	root := t.TempDir()
	dirs := Directories{Worktree: root, Common: root}
	if err := os.Mkdir(filepath.Join(root, "refs"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("refs/tmp.lock", "in progress")
	write("refs/alias", "ref: refs/target")
	if _, ok := dirs.ReadRefs(); !ok {
		t.Fatal("expected snapshot with symbolic ref and lock")
	}
	for _, ref := range []Ref{"refs/alias", "refs/../config", "HEAD"} {
		if _, ok := dirs.ReadRef(ref); ok {
			t.Errorf("expected fallback for %q", ref)
		}
	}
	write("refs/alias", "invalid")
	if _, ok := dirs.ReadRefs(); ok {
		t.Fatal("accepted invalid loose ref")
	}
	write("refs/alias", strings.Repeat("a", 64))
	if _, ok := dirs.ReadRefs(); !ok {
		t.Fatal("rejected SHA-256 ref")
	}
	write("reftable", "")
	if _, ok := dirs.ReadRefs(); ok {
		t.Fatal("accepted reftable")
	}
	if _, ok := dirs.ReadRef("refs/alias"); ok {
		t.Fatal("accepted loose ref in reftable repo")
	}
}
