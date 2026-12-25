package engine

import (
	"maps"
	"time"
)

// checkHistory belongs to a single watcher or staged commit attempt.
// Callers serialize updates from concurrent checks in checkRun.execute.
type checkHistory struct {
	passed map[EvidenceKey]time.Duration
	failed map[EvidenceKey]failures
}

func (h *checkHistory) recordPass(key EvidenceKey, took time.Duration) {
	if h.passed == nil {
		h.passed = make(map[EvidenceKey]time.Duration)
	}
	h.passed[key] = took
}

// A retry can invalidate passes without erasing the failure history used
// to recognize a flaky check on its next pass.
func (h *checkHistory) forgetPasses() { clear(h.passed) }

// forGroup is what checks that run beside a landing start from. They record what they find
// in this copy.
func (h *checkHistory) forGroup() checkHistory {
	return checkHistory{passed: maps.Clone(h.passed), failed: maps.Clone(h.failed)}
}

// learn takes in what such a copy found out.
func (h *checkHistory) learn(from checkHistory) {
	for key, took := range from.passed {
		h.recordPass(key, took)
	}
	for key, f := range from.failed {
		if h.failed == nil {
			h.failed = map[EvidenceKey]failures{}
		}
		if f.count > h.failed[key].count {
			h.failed[key] = f
		}
	}
}

// failures is how often a check failed with one evidence key, in this process or in
// earlier tries to commit the same files.
type failures struct {
	count  int
	output string // the end of what it printed the last time
}

// recordFailure counts a failure. An environment can break and recover with the same commit
// in it, which says nothing about the check.
func (h *checkHistory) recordFailure(c plannedCheck, output string) {
	if c.outside {
		return
	}
	if h.failed == nil {
		h.failed = map[EvidenceKey]failures{}
	}
	h.failed[c.key] = failures{h.failed[c.key].count + 1, tail(output)}
}
