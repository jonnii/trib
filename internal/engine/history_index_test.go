package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHistoryIndexSharesOnlyUnchangedRecords(t *testing.T) {
	var h historyIndex
	const a = "a\ntree\nparent\n2026-01-01T00:00:00Z\nc@example.com\nsubject\nTrib-Evidence: test passed key=k run=2s failed=1\x00"
	const b = "b\nother\na\n2026-01-02T00:00:00Z\nc@example.com\nnext\x00"
	old := h.parse(a)
	next := h.parse(b + "\n" + a)
	if len(next) != 2 || next[0].sha != "b" || next[1] != old[0] {
		t.Fatal("overlapping history was not reused in Git order")
	}
	if proofs := next[1].proofs; len(proofs) != 1 || proofs[0].run != 2*time.Second || proofs[0].failed != 1 {
		t.Fatalf("proofs: %+v", proofs)
	}
	rewritten := h.parse(strings.Replace(a, "parent", "", 1))
	if len(rewritten) != 1 || len(rewritten[0].parents) != 0 || old[0].parents[0] != "parent" {
		t.Fatal("changed history reused stale parents")
	}
	h.bytes = historyBytes
	h.parse(b + "new\nt\n\nd\nc\nm")
	if len(h.entries) != 1 || h.parse(a)[0] == old[0] {
		t.Fatal("index did not evict old records")
	}
}

func BenchmarkHistoryIndex(b *testing.B) {
	var log strings.Builder
	for i := range mostPast {
		fmt.Fprintf(&log, "%040x\ntree\nparent\n2026-01-01T00:00:00Z\nc@example.com\nsubject\nTrib-Evidence: test passed key=%d run=2s\x00\n", i, i)
	}
	for _, warm := range []bool{false, true} {
		b.Run(fmt.Sprintf("warm=%t", warm), func(b *testing.B) {
			var h historyIndex
			h.parse(log.String())
			b.ReportAllocs()
			for b.Loop() {
				if !warm {
					h.entries = nil
				}
				h.parse(log.String())
			}
		})
	}
}
