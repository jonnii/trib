package engine

import "testing"

func TestIndividualRefs(t *testing.T) {
	f := newFixture(t)
	r := f.repo
	first := f.git("rev-parse", "HEAD")
	check := func(name, want string) {
		t.Helper()
		if got, err := r.ref("refs/heads/" + name); err != nil || got != want {
			t.Fatalf("%s: got %q, %v, want %q", name, got, err, want)
		}
	}
	check("main", first)
	f.git("branch", "main-old")
	f.git("pack-refs", "--all")
	check("main", first)
	check("missing", "")
	f.git("commit", "-q", "--allow-empty", "-m", "next")
	next := f.git("rev-parse", "HEAD")
	check("main", next)
	f.git("symbolic-ref", "refs/heads/alias", "refs/heads/main")
	check("alias", next)
	check("main-old", first)
	f.git("branch", "-D", "main-old")
	check("main-old", "")
}
