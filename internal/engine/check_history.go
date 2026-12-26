package engine

import (
	"maps"
	"slices"
	"time"
)

// checkHistory belongs to a single watcher or staged commit attempt.
// Callers serialize updates from concurrent checks in checkRun.execute.
type checkHistory struct {
	passed map[EvidenceKey]pastPass
	failed map[EvidenceKey]failures
	// worked is when each check last passed, on whatever files. So whatever it needs was there.
	worked map[string]time.Time
}

// pastPass is how long a check took when it passed, and where that was.
type pastPass struct {
	took time.Duration
	on   Platform
	// muted are the tests that failed, so that it only counts while they are muted.
	muted []string
}

func (h *checkHistory) recordPass(key EvidenceKey, p pastPass) {
	if h.passed == nil {
		h.passed = make(map[EvidenceKey]pastPass)
	}
	h.passed[key] = p
}

// trailer is the evidence of a check that passed.
func (h *checkHistory) trailer(c plannedCheck) string {
	p := h.passed[c.key]
	return afterMuted(afterFailures(trailer(c.name, c.key, p.took, p.on), h.failed[c.key].count), p.muted)
}

func (h *checkHistory) sawWork(check string, at time.Time) {
	if h.worked == nil {
		h.worked = map[string]time.Time{}
	}
	h.worked[check] = at
}

// workedSince says whether all of some checks passed on something after a time.
func (h *checkHistory) workedSince(checks []string, at time.Time) bool {
	return len(checks) > 0 && !slices.ContainsFunc(checks, func(c string) bool { return !h.worked[c].After(at) })
}

// A retry can invalidate passes without erasing the failure history used
// to recognize a flaky check on its next pass.
func (h *checkHistory) forgetPasses() { clear(h.passed) }

// forGroup is what checks that run beside a landing start from. They record what they find
// in this copy.
func (h *checkHistory) forGroup() checkHistory {
	return checkHistory{passed: maps.Clone(h.passed), failed: maps.Clone(h.failed), worked: maps.Clone(h.worked)}
}

// learn takes in what such a copy found out.
func (h *checkHistory) learn(from checkHistory) {
	for key, p := range from.passed {
		h.recordPass(key, p)
	}
	for check, at := range from.worked {
		if at.After(h.worked[check]) {
			h.sawWork(check, at)
		}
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
	output string        // the end of what it printed the last time
	tests  []string      // which of its tests failed then, as far as that is known
	failed []TestResult  // those of all its runs, but not of too many
	took   time.Duration // all of these runs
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
	f, failed := h.failed[c.key], c.tests.failed()
	f.count, f.output, f.tests, f.took = f.count+1, tail(output), testNames(failed), f.took+c.took
	for _, r := range failed {
		if len(f.failed) < mostNamed && !slices.ContainsFunc(f.failed, r.same) {
			f.failed = append(slices.Clip(f.failed), r) // copies share the rest
		}
	}
	h.failed[c.key] = f
}
