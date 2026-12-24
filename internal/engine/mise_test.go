package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// miseLog puts a stand-in for mise on the path, which logs the task that it runs.
func miseLog(t *testing.T, f *fixture) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ntest -f web/a && echo \"$3\" >> " + f.log + "\n"
	if err := os.WriteFile(filepath.Join(dir, "mise"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestAToolUpgradeRerunsMiseChecks(t *testing.T) {
	f := newSerialFixture(t)
	miseLog(t, f)
	f.write("mise.toml", "[tools]\nnode = \"26.1.0\"\n")
	f.withParts(`ignore: ["*.toml"]
checks:
  web: {mise: web, files: [web]}
  all: {mise: all}
  plain: {run: echo plain >> LOG, files: [web]}
stages:
  - name: fast
    checks: [web, all, plain]
`)
	f.write("web/b", "")
	for _, step := range []struct{ file, ran string }{
		{"readme", "all plain web"},
		{"elsewhere", "all"},
		{"mise.toml", "all web"},
		{"mise.lock", "all web"},
		{".mise.ci.toml", "all web"},
		{".config/mise/conf.d/tools.toml", "all web"},
		{".mise/tasks/web", "all web"},
		{"web/.node-version", "all plain web"},
		{"other.toml", ""},
	} {
		f.write(step.file, "# "+step.file)
		if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", step.file}); err != nil {
			t.Fatal(step.file, err)
		}
		if got := f.ran(); got != step.ran {
			t.Errorf("%s ran %q, want %q", step.file, got, step.ran)
		}
	}
}

func TestCommitWarnsOfLooseTools(t *testing.T) {
	f := newSerialFixture(t)
	miseLog(t, f)
	warned := func(file, text string) bool {
		t.Helper()
		f.out.Reset()
		f.write(file, text)
		if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", file}); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(f.out.String(), "node latest")
	}
	f.write("mise.toml", "[tools]\nnode = \"latest\"\n")
	f.withParts("checks: {web: 'true'}\nstages: [{name: fast, checks: [web]}]")
	if warned("web/b", "") {
		t.Error("warned though no check uses mise")
	}
	if !warned("trib.yaml", "checks: {web: {mise: web}}\nstages: [{name: fast, checks: [web]}]") {
		t.Errorf("no warning: %s", f.out)
	}
	if warned("mise.lock", "[[tools.node]]\nversion = \"26.1.0\"\n") {
		t.Error("warned though it is locked")
	}
}
