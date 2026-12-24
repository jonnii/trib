package engine

import "slices"

// batchPolicy tracks how much work to try together on one target branch.
type batchPolicy struct {
	limit      int      // zero starts at maxTogether
	landed     int      // successes since the last rejection on a healthy branch
	suspects   []string // tips that failed together, in queue order
	cleared    []string // tips that failed with those, but can't be to blame
	failed     []string // what the checks that failed for those had seen, as evidence keys
	brokenHead string   // isolate fixes while this commit is the target
	from       string   // the run that failed and led to any of this
}

func (b *batchPolicy) retain(waiting []Request) {
	gone := func(sha string) bool { return !contains(waiting, sha) }
	b.suspects, b.cleared = slices.DeleteFunc(b.suspects, gone), slices.DeleteFunc(b.cleared, gone)
}

// choose leaves the full queue available for conflict checks.
func (b batchPolicy) choose(head string, waiting []Request) []Request {
	limit := b.limit
	if limit == 0 {
		limit = maxTogether
	}
	only := func(tips []string) []Request {
		return slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool { return !slices.Contains(tips, q.SHA) })
	}
	switch {
	case b.brokenHead == head:
		limit = 1
	case len(b.cleared) > 0:
		return only(b.cleared) // it doesn't have to wait for the search
	case len(b.suspects) > 0:
		return only(b.suspects[:max(1, len(b.suspects)/2)])
	}
	return slices.Clone(waiting[:min(len(waiting), limit)])
}

// source returns the run that failed and has this work tried by itself now, if one did.
func (b batchPolicy) source(head string, work []Request) string {
	if b.brokenHead == head || slices.ContainsFunc(work, func(q Request) bool {
		return slices.Contains(b.suspects, q.SHA) || slices.Contains(b.cleared, q.SHA)
	}) {
		return b.from
	}
	return ""
}

func (b *batchPolicy) accept(work []Request) {
	b.landed += len(work)
	landed := func(sha string) bool { return contains(work, sha) }
	b.suspects, b.cleared = slices.DeleteFunc(b.suspects, landed), slices.DeleteFunc(b.cleared, landed)
	if len(b.suspects)+len(b.cleared) == 0 && b.limit != 0 {
		b.limit = min(2*b.limit, maxTogether)
	}
}

type failureDecision struct {
	confirm          bool
	checkEnvironment bool
}

// afterFailure decides what to investigate once we know which checks also
// failed without the work. Split a failing batch before blaming the environment
// unless the branch itself failed. A lone failure is confirmed already if the same checks
// failed for a batch, on the same files.
func (b batchPolicy) afterFailure(a *attempt, twice bool) failureDecision {
	single := len(a.work) == 1
	broken := len(a.before) > 0
	again := !slices.ContainsFunc(a.failed, func(c plannedCheck) bool { return !slices.Contains(b.failed, c.key) })
	return failureDecision{
		confirm:          single && !broken && !twice && !again,
		checkEnvironment: single || broken,
	}
}

// retry reports whether to try one fix at a time. If every failure was
// present on the target, batching can hide a fix. Otherwise bisect what can be to
// blame, after landing the rest.
func (b *batchPolicy) retry(a *attempt) bool {
	b.forget()
	b.from = a.run.ID
	if len(a.before) > 0 && len(a.before) == len(a.failed) {
		b.brokenHead = a.head
		return true
	}
	b.failed = nil
	for _, c := range a.failed {
		b.failed = append(b.failed, c.key)
	}
	for _, q := range a.work {
		if len(a.suspects) == 0 || contains(a.suspects, q.SHA) {
			b.suspects = append(b.suspects, q.SHA)
		} else {
			b.cleared = append(b.cleared, q.SHA)
		}
	}
	return false
}

// forget starts over with whatever is in line.
func (b *batchPolicy) forget() { b.suspects, b.cleared = nil, nil }

func (b *batchPolicy) reject(healthy bool) {
	b.forget()
	if healthy {
		b.limit = min(max(2, b.landed*2), maxTogether)
		b.landed = 0
	}
}
