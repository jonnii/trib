package engine

import (
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/protocol"
)

func TestLooseMarkersMatchGit(t *testing.T) {
	f := newFixture(t)
	r := f.repo
	refs, branches := protocol.RequestPrefix("main"), protocol.Branches+protocol.RequestBranchPrefix("main")
	args := []string{"for-each-ref", "--sort=-committerdate", markerFormat, refs, branches}
	// Older versions of Git write +00:00 in place of Z.
	same := func(a, b string) bool {
		return strings.ReplaceAll(a, "+00:00\x00", "Z\x00") == strings.ReplaceAll(b, "+00:00\x00", "Z\x00")
	}
	check := func(loose bool) {
		t.Helper()
		want, err := r.run(args...)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := r.read(args); ok != loose || ok && !same(got, want) {
			t.Fatalf("loose = %v, got %q, Git returned %q", ok, got, want)
		}
		before := gitRuns(r.Dir)
		if got, err := r.git(args...); err != nil || !same(got, want) {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
		if n := gitRuns(r.Dir) - before; loose && n != 0 {
			t.Fatalf("ran Git %d times for loose markers", n)
		}
	}
	check(true)
	add := func(ref, date, title string) {
		t.Helper()
		id, err := r.commands().RunEnv(t.Context(), []string{"GIT_COMMITTER_DATE=" + date}, title+"\n\nSubmitted: 123\nTrib-Branch: topic\n", "commit-tree", "HEAD^{tree}", "-p", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		f.git("update-ref", ref, id)
	}
	add(refs+"a", "@1700000000 +0530", "Older")
	add(branches+"b", "@1700000010 -0330", "First tie")
	add(refs+"c", "@1700000010 +0000", "Second tie")
	check(true)
	add(refs+"a", "@1700000020 +0000", "Newer")
	check(true)
	add(refs+"d", "@1700000030 +0000", "Multiple\nlines")
	check(false)
	f.git("update-ref", "-d", refs+"d")
	add(refs+"e", "@1700000040 +0000", "Packed")
	f.git("repack", "-ad")
	check(false)
}
