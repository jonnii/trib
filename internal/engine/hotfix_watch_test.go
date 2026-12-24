package engine

import (
	"testing"

	"github.com/jonnii/trib/internal/protocol"
)

func TestHotfixDeploymentDirection(t *testing.T) {
	fixes := []string{"latest", "first"}
	for _, tc := range []struct {
		previous, running string
		keep              bool
	}{
		{"", "base", true},
		{"", "first", true},
		{"base", "latest", true},
		{"first", "latest", true},
		{"latest", "first", false},
		{"first", "base", false},
		{"latest", "release", false},
		{"base", "unrelated", false},
	} {
		if got := advancesHotfix(fixes, "base", tc.previous, tc.running); got != tc.keep {
			t.Errorf("%q -> %q: keep = %t", tc.previous, tc.running, got)
		}
	}
}

func TestLateSkippedResultAfterRollback(t *testing.T) {
	a, _ := twoMachines(t)
	base := a.git("rev-parse", "main")
	branch := hotfixBranch("production")
	a.git("switch", "-q", "-c", branch)
	a.write("fix", "fixed")
	a.git("commit", "-qm", "fix")
	tip := a.git("rev-parse", "HEAD")
	a.git("push", "-q", "origin", branch)
	a.events = newRecorder(a.repo, "main")
	s := &stageHotfixes{
		lander: &lander{Trib: a.Trib, branch: branch, hotfix: "production"},
		kept:   hotfixReport{Running: tip, Runs: []hotfixRun{{Commit: tip}}},
		busy:   true,
	}
	// The watcher retires the branch while a skipped check is still running.
	if gone, err := s.track(t.Context(), "main", tip, base); err != nil || !gone {
		t.Fatalf("rollback: gone=%v, err=%v", gone, err)
	}
	ref := protocol.Hotfixes + "production"
	before := a.git("rev-parse", ref)
	s.runSkipped(t.Context(), a.Trib, tip, nil)
	if s.busy || len(s.kept.Runs) != 0 || a.git("rev-parse", ref) != before {
		t.Fatalf("late result changed the retired report: %+v", s.kept)
	}
}
