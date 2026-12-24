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

func TestRefViewDoesNotPolluteLiveAnswers(t *testing.T) {
	f := newFixture(t)
	old := f.git("rev-parse", "HEAD")
	all, ok := f.repo.refs()
	if !ok {
		t.Fatal("missing refs")
	}
	reader := f.repo
	reader.view = &all
	f.git("commit", "--allow-empty", "-qm", "moved")
	if got, err := reader.ref("refs/heads/main"); err != nil || got != old {
		t.Fatal(got, err)
	}
	if got, err := f.repo.ref("refs/heads/main"); err != nil || got == old {
		t.Fatal(got, err)
	}
	// Git resolves names itself on a cache miss. Its answer for the new main
	// must never be stored under the object ID in the older view.
	if _, err := reader.git("log", "-1", "--format=%H", "main"); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.git("log", "-1", "--format=%H", old); err != nil || got != old {
		t.Fatal(got, err)
	}
}

func TestSnapshotReadsNewRefsEachTime(t *testing.T) {
	a, b := twoMachines(t)
	before, err := b.Snapshot(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	a.push("other")
	after, err := b.Snapshot(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if before.Commits[0].SHA == after.Commits[0].SHA || after.Commits[0].SHA != a.git("rev-parse", "HEAD") || b.repo.view != nil {
		t.Fatal("stale snapshot")
	}
}
