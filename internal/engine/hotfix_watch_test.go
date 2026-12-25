package engine

import (
	"testing"

	"github.com/jonnii/trib/internal/protocol"
)

func TestHotfixClaimsShareOnePublication(t *testing.T) {
	a, b := twoMachines(t)
	a.events = asWatch(a, 0)
	h := hotfixer{Trib: a.Trib, by: map[string]*stageHotfixes{}}
	if _, err := h.stage(t.Context(), "main", "production", "fast"); err != nil {
		t.Fatal(err)
	}
	if got := b.remote("rev-list", "--count", protocol.Events+"main"); got != "1" {
		t.Fatalf("got %s publications, want one", got)
	}
	if err := b.repo.fetch(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	log := newEventLog(b.repo, "main")
	if _, err := log.read(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"queue/" + hotfixBranch("production"), "hotfixes/production"} {
		if log.heard[name].ID != a.events.log.writer.ID {
			t.Errorf("missing claim for %s", name)
		}
	}
}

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
