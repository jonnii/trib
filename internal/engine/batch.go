package engine

import "slices"

// batchPolicy tracks how much work to try together on one target branch.
type batchPolicy struct {
	limit      int      // zero starts at maxTogether
	landed     int      // successes since the last rejection on a healthy branch
	suspects   []string // tips that failed together, in queue order
	failedTree string
	brokenHead string // isolate fixes while this commit is the target
}

func (b *batchPolicy) retain(waiting []Request) {
	b.suspects = slices.DeleteFunc(b.suspects, func(sha string) bool { return !contains(waiting, sha) })
}

// choose leaves the full queue available for conflict checks.
func (b batchPolicy) choose(head string, waiting []Request) []Request {
	limit := b.limit
	if limit == 0 {
		limit = maxTogether
	}
	switch {
	case b.brokenHead == head:
		limit = 1
	case len(b.suspects) > 0:
		n := max(1, len(b.suspects)/2)
		return slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool { return !slices.Contains(b.suspects[:n], q.SHA) })
	}
	return slices.Clone(waiting[:min(len(waiting), limit)])
}

func (b *batchPolicy) accept(work []Request) {
	b.landed += len(work)
	b.suspects = slices.DeleteFunc(b.suspects, func(sha string) bool { return contains(work, sha) })
	if len(b.suspects) == 0 && b.limit != 0 {
		b.limit = min(2*b.limit, maxTogether)
	}
}

type failureDecision struct {
	confirm          bool
	checkEnvironment bool
}

// afterFailure decides what to investigate once we know which checks also
// failed without the work. Split a failing batch before blaming the environment
// unless the branch itself failed. Confirm a lone failure only once per tree.
func (b batchPolicy) afterFailure(a *attempt, twice bool) failureDecision {
	single := len(a.work) == 1
	broken := len(a.before) > 0
	return failureDecision{
		confirm:          single && !broken && !twice && a.tree != b.failedTree,
		checkEnvironment: single || broken,
	}
}

// retry reports whether to try one fix at a time. If every failure was
// present on the target, batching can hide a fix. Otherwise bisect the batch.
func (b *batchPolicy) retry(a *attempt) bool {
	b.suspects = nil
	if len(a.before) > 0 && len(a.before) == len(a.failed) {
		b.brokenHead = a.head
		return true
	}
	b.failedTree = a.tree
	for _, q := range a.work {
		b.suspects = append(b.suspects, q.SHA)
	}
	return false
}

func (b *batchPolicy) reject(healthy bool) {
	b.suspects = nil
	if healthy {
		b.limit = min(max(2, b.landed*2), maxTogether)
		b.landed = 0
	}
}
