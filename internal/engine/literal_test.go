package engine

import "testing"

func TestLiteralInputsMatchGit(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{".gitignore", "src/.gitattributes", "src/lib/.gitignore", "src/lib/main.go", "src/lib/tab\tand\nnewline", "src/library/unrelated", "src/test", "other"} {
		f.write(name, "")
	}
	f.git("commit", "-qm", "files")
	tree := f.git("rev-parse", "HEAD^{tree}")
	for _, paths := range [][]string{{"src/lib"}, {"src/lib/main.go", "other"}, {"src", "other"}, {"missing"}, {"src/lib", "absent"}, {"src/lib/tab\tand\nnewline"}, {"src/lib", "src/lib/main.go"}} {
		want, why, err := f.repo.selectFiles(tree, paths, nil, false, subsetCache{})
		if err != nil {
			t.Fatal(err)
		}
		got, note, err := f.repo.only(tree, paths, nil, subsetCache{})
		if err != nil || got != want || note != why {
			t.Errorf("%q: got %s %q %v, want %s %q", paths, got, note, err, want, why)
		}
	}
}
