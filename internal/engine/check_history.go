package engine

import "time"

// checkHistory belongs to a single watcher or staged commit attempt.
// Callers serialize updates from concurrent checks in checkRun.execute.
type checkHistory struct {
	passed map[string]time.Duration
	failed map[string]failures
}

func (h *checkHistory) recordPass(key string, took time.Duration) {
	if h.passed == nil {
		h.passed = make(map[string]time.Duration)
	}
	h.passed[key] = took
}

// A retry can invalidate passes without erasing the failure history used
// to recognize a flaky check on its next pass.
func (h *checkHistory) forgetPasses() { clear(h.passed) }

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
		h.failed = map[string]failures{}
	}
	h.failed[c.key] = failures{h.failed[c.key].count + 1, tail(output)}
}
