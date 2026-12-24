package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jonnii/trib/adapter"
)

func TestMerge(t *testing.T) {
	bin := t.TempDir()
	// It solves whatever isn't called hard, and keeps copies the way that Mergiraf does.
	script := `#!/bin/sh
test "$1 $2 $3 $4 $5 $6 $7" = "merge base ours theirs --output merged --path-name" || exit 2
mkdir "$XDG_DATA_HOME/mergiraf" || exit 3
cat base ours theirs > merged
case $8 in *hard*) exit 1 ;; esac
`
	if err := os.WriteFile(filepath.Join(bin, "mergiraf"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", t.TempDir())
	a, err := merge(t.Context(), adapter.MergeRequest{Files: []adapter.ConflictFile{
		{Path: "hard.go", Base: "a", Ours: "b", Theirs: "c"},
		{Path: "dir/easy.go", Base: "1\n", Ours: "2\n", Theirs: "3\n\n"},
	}})
	if err != nil || len(a.Files) != 1 || a.Files[0].Path != "dir/easy.go" || *a.Files[0].Merged != "1\n2\n3\n\n" {
		t.Errorf("%+v, %v", a, err)
	}
	if left, _ := os.ReadDir(os.TempDir()); len(left) > 0 {
		t.Errorf("left %v behind", left)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := merge(t.Context(), adapter.MergeRequest{}); err == nil {
		t.Error("nobody would know that mergiraf is missing")
	}
}
