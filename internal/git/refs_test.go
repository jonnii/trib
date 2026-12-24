package git

import (
	"slices"
	"testing"
)

func TestQualifiedRefs(t *testing.T) {
	const name = "release/next"
	if branch, ok := Branch(name).BranchName(); !ok || branch != name {
		t.Fatalf("branch = %q, %v", branch, ok)
	}
	if _, ok := Tag(name).BranchName(); ok {
		t.Fatal("tag identified as a branch")
	}
	if got := RemoteBranch("origin", name); got != "refs/remotes/origin/release/next" {
		t.Fatal(got)
	}
}

func TestVerifyRevision(t *testing.T) {
	r := Revision("HEAD~1")
	if !slices.Equal(r.VerifyCommit(), []string{"rev-parse", "--verify", "--end-of-options", "HEAD~1^{commit}"}) {
		t.Fatal(r.VerifyCommit())
	}
	if !slices.Equal(r.VerifyTree(), []string{"rev-parse", "--verify", "--end-of-options", "HEAD~1^{tree}"}) {
		t.Fatal(r.VerifyTree())
	}
}
