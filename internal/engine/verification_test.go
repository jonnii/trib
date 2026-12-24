package engine

import "testing"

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
