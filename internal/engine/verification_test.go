package engine

import (
	"testing"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

func TestVerificationHistory(t *testing.T) {
	a, b := twoMachines(t)
	first := a.git("rev-parse", "main")
	// Upgrade from an existing confidence tag, with no history ref.
	a.git("push", "-q", "origin", "main:refs/tags/confidence/fast")
	a.push("skipped")
	a.push("second")
	second := a.git("rev-parse", "main")
	if err := a.run(); err != nil {
		t.Fatal(err)
	}
	a.push("third")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if err := a.run(); err != nil {
		t.Fatal(err)
	}
	past, err := a.repo.previousPasses("fast")
	if err != nil || len(past) != 2 || !past[first] || !past[second] {
		t.Fatalf("previous passes = %v, %v", past, err)
	}
}

func TestStalePassHistoryLeavesConfidenceUnchanged(t *testing.T) {
	f := newFixture(t)
	old := f.git("rev-parse", "HEAD")
	f.git("tag", "confidence/fast", old)
	f.git("update-ref", protocol.Passes+"fast", old)
	f.write("new", "")
	f.git("commit", "-qm", "next")
	next := f.git("rev-parse", "HEAD")
	tx := git.Transaction{
		{Ref: "refs/tags/confidence/fast", Old: old, New: next},
		{Ref: protocol.Passes + "fast", New: next}, // another verifier already created it
	}
	if err := f.repo.publishVerification(t.Context(), tx, false); err == nil {
		t.Fatal("accepted stale pass history")
	}
	f.wantTag(old)
}
