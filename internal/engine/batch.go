package engine

import (
	"math"
	"slices"
)

// batchPolicy tracks how much work to try together on one target branch.
type batchPolicy struct {
	ceiling    int           // zero uses DefaultBatch, negative removes the ceiling
	limit      int           // temporary lower limit after failure
	size       int           // how much failed together before the search among these began
	suspects   []string      // tips that failed together, in queue order
	cleared    []string      // tips that failed with those, but can't be to blame
	failed     []EvidenceKey // what the checks that failed for those had seen, as evidence keys
	brokenHead string        // isolate fixes while this commit is the target
	from       string        // the run that failed and led to any of this
	narrowed   bool          // the suspects were found with a quick check, so failures are cheap
}

func (b *batchPolicy) retain(waiting []Request) {
	gone := func(sha string) bool { return !contains(waiting, sha) }
	b.suspects, b.cleared = slices.DeleteFunc(b.suspects, gone), slices.DeleteFunc(b.cleared, gone)
}

// most is how much work to try together when nothing has failed that is still in line.
func (b batchPolicy) most() int {
	if b.limit == 0 {
		return b.maximum()
	}
	return min(b.limit, b.maximum())
}

func (b batchPolicy) maximum() int {
	switch {
	case b.ceiling < 0:
		return math.MaxInt
	case b.ceiling == 0:
		return DefaultBatch
	default:
		return b.ceiling
	}
}

// searching says whether some of this work failed among others.
func (b batchPolicy) searching(work []Request) bool {
	return slices.ContainsFunc(work, func(q Request) bool {
		return slices.Contains(b.suspects, q.SHA) || slices.Contains(b.cleared, q.SHA)
	})
}

// choose leaves the full queue available for conflict checks. below is what each piece of
// work builds on, by commit. A stack isn't cut at the limit if the rest of it comes next.
func (b batchPolicy) choose(head string, waiting []Request, below map[string][]Request) []Request {
	only := func(tips []string) []Request {
		return slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool { return !slices.Contains(tips, q.SHA) })
	}
	switch {
	case b.brokenHead == head:
		return slices.Clone(waiting[:min(len(waiting), 1)])
	case len(b.cleared) > 0:
		return only(b.cleared) // it doesn't have to wait for the search
	case len(b.suspects) > 0:
		return only(b.suspects[:max(1, len(b.suspects)/2)])
	}
	n := min(len(waiting), b.most())
	for n < min(len(waiting), b.maximum()) && slices.ContainsFunc(below[waiting[n].SHA], func(p Request) bool { return contains(waiting[:n], p.SHA) }) {
		n++
	}
	return slices.Clone(waiting[:n])
}

// source returns the run that failed and has this work tried by itself now, if one did.
func (b batchPolicy) source(head string, work []Request) string {
	if b.brokenHead == head || b.searching(work) {
		return b.from
	}
	return ""
}

func (b *batchPolicy) accept(work []Request) {
	landed := func(sha string) bool { return contains(work, sha) }
	b.suspects, b.cleared = slices.DeleteFunc(b.suspects, landed), slices.DeleteFunc(b.cleared, landed)
	if len(b.suspects)+len(b.cleared) == 0 && b.limit != 0 {
		b.limit += min(b.limit, b.maximum()-b.limit)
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

type landingAction uint8

const (
	rejectSingle landingAction = iota
	isolateFixes
	splitBatch
)

// shrink limits the next ordinary batch after a confirmed failure.
func (b *batchPolicy) shrink(size int) {
	b.limit = min(b.most(), max(2, size/2))
}

// afterFailedLanding plans the next batch without changing the live policy.
// The caller can still fail to record a rejection and must then keep the
// previous policy.
func (b batchPolicy) afterFailedLanding(a *attempt) (batchPolicy, landingAction) {
	if !b.searching(a.work) {
		b.size = min(len(a.work), b.most())
		if len(a.work) == 1 {
			b.size = b.most() // nothing failed together, so that says little about the size
		}
	}
	narrowed := b.narrowed && b.searching(a.work)
	b.forget()
	if len(a.work) == 1 {
		if len(a.before) == 0 && !narrowed {
			// One bad piece says little about the rest, so only halve what failed. If much
			// of the work is bad, that fails too, and so on.
			b.shrink(b.size)
		}
		return b, rejectSingle
	}
	b.from = a.run.ID
	// If all failures were already present, batching can hide a fix.
	if len(a.before) > 0 && len(a.before) == len(a.failed) {
		b.brokenHead = a.head
		return b, isolateFixes
	}
	// Bisect only the suspects after landing the cleared work.
	b.failed = nil
	for _, c := range a.failed {
		b.failed = append(b.failed, c.key)
	}
	b.narrowed = a.narrowed
	for _, q := range a.work {
		if contains(a.unsure, q.SHA) {
			continue
		}
		if len(a.suspects) == 0 || contains(a.suspects, q.SHA) {
			b.suspects = append(b.suspects, q.SHA)
		} else {
			b.cleared = append(b.cleared, q.SHA)
		}
	}
	return b, splitBatch
}

// forget starts over with whatever is in line.
func (b *batchPolicy) forget() { b.suspects, b.cleared, b.narrowed = nil, nil, false }
