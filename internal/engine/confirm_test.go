package engine

import (
	"strings"
	"testing"
)

func TestConfirmMissingRequest(t *testing.T) {
	a, b := twoMachines(t)
	a.push("landed")
	request := a.git("rev-parse", "HEAD")
	// Keep the old origin/main and no request marker, as if a landing
	// happened partway through the remote's ref advertisement.
	b.git("fetch", "-q", "origin", request)
	if b.git("rev-parse", "origin/main") == request {
		t.Fatal("need stale target")
	}
	done, err := b.answer(t.Context(), "main", "topic", request, func(string) {}, true)
	if !done || err != nil {
		t.Fatalf("landed: done=%v err=%v", done, err)
	}
	b.git("commit", "-q", "--allow-empty", "-m", "withdrawn")
	_, err = b.answer(t.Context(), "main", "topic", b.git("rev-parse", "HEAD"), func(string) {}, true)
	if err == nil || !strings.Contains(err.Error(), "changed on origin") {
		t.Fatalf("withdrawn: %v", err)
	}
}
