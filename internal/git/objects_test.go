package git

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLooseObjectsMatchGit(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			git := func(input string, args ...string) string {
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Stdin = strings.NewReader(input)
				data, err := cmd.Output()
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSuffix(string(data), "\n")
			}
			git("", "init", "-q", "--object-format="+format)
			common := filepath.Join(dir, ".git")
			for _, data := range []string{"", "abc\x00def\n", strings.Repeat("abc", 20000)} {
				id := git(data, "hash-object", "-w", "--stdin")
				tree := git("100644 blob "+id+"\tfile name\n", "mktree")
				kind, raw, ok := LooseObject(common, tree)
				if !ok || kind != "tree" {
					t.Fatal("missing tree")
				}
				got, ok := TreeEntry(raw, len(tree), "file name")
				if !ok || got != id {
					t.Fatalf("entry %q, want %q", got, id)
				}
				if _, ok := TreeEntry(raw[:len(raw)-1], len(tree), "file name"); ok {
					t.Fatal("accepted truncated tree")
				}
				kind, blob, ok := LooseObject(common, got)
				if !ok || kind != "blob" || !bytes.Equal(blob, []byte(data)) {
					t.Fatal("wrong blob contents")
				}
			}
		})
	}
}
