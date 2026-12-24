package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestCommitSkipsOnlyForOneHotfix(t *testing.T) {
	f := newFixture(t)
	f.write("broken", "first")
	args := []string{"-m", "hotfix"}
	if err := f.Commit(t.Context(), CommitOptions{Skip: "good"}, args); err == nil || !strings.Contains(err.Error(), "-why") {
		t.Fatalf("missing reason: %v", err)
	}
	if err := f.Commit(t.Context(), CommitOptions{Skip: "good", Why: "service\n down"}, args); err != nil {
		t.Fatal(err)
	}
	if message := f.git("log", "-1", "--format=%B"); !strings.Contains(message, "Trib-Skip: good\nTrib-Skip-Reason: service down") {
		t.Fatal(message)
	}
	f.write("broken", "second")
	if err := f.Commit(t.Context(), CommitOptions{}, []string{"-m", "ordinary"}); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("next commit: %v", err)
	}
}
