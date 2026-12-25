package engine

import (
	"path/filepath"
	"testing"

	"github.com/jonnii/trib/internal/protocol"
)

// A shallow clone lacks the commits that say that old work has landed.
func TestLandedWorkIsNotInLineInAShallowClone(t *testing.T) {
	a, b := twoMachines(t)
	a.work("old", "one", "")
	a.git("push", "-q", "origin", "old")
	a.git("commit", "-q", "--allow-empty", "-m", "ask\n\n"+requestTrailer+": main")
	a.git("push", "-q", "origin", "old", "old:main")
	for range 3 {
		a.git("commit", "-q", "--allow-empty", "-m", "later")
	}
	a.git("push", "-q", "origin", "HEAD:main")
	a.git("switch", "-q", "-c", "new")
	a.add("two")

	dir := filepath.Join(t.TempDir(), "clone")
	b.git("clone", "-q", "--depth=1", "--no-single-branch", "file://"+a.git("remote", "get-url", "origin"), dir)
	repo := Repo{Dir: dir}
	c := &fixture{newTrib(repo, newLocal(repo, 1), b.out), t, b.out, b.log}
	if c.git("rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("the clone isn't shallow")
	}
	c.git(append([]string{"fetch", "-q", "--depth=1", "origin"}, protocol.FetchRefspecs()...)...)
	if scan, err := c.repo.scan("main", c.git("rev-parse", "origin/main")); err != nil || len(scan.requests) != 1 {
		t.Fatalf("requests before = %+v, %v; want the old one, or this shows nothing", scan.requests, err)
	}
	c.wantBranches("new: add two, 1 commit")
	if q := c.queued(); len(q.Requests) != 0 {
		t.Errorf("in line: %+v", q.Requests)
	}
	if c.git("rev-parse", "--is-shallow-repository") != "false" {
		t.Error("the clone is still shallow")
	}
}
