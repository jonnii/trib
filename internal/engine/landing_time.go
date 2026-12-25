package engine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// LandingTiming is one timed handover. Older watchers recorded only the total.
type LandingTiming struct {
	Seconds float64
	Phases  *LandingPhases
}

// LandingPhases partitions elapsed wall time through creation of the merge.
type LandingPhases struct {
	Approval, Queue, Verification, Merge time.Duration
	// Retries is the part of Queue in which checks of this work ran and failed, by itself or
	// among other work. Older watchers left it out.
	Retries time.Duration
}

type landingClock struct {
	start        time.Time // beginning of the final batch attempt
	verification time.Duration
	checked      int // the checks that this watcher ran for it
}

func (c landingClock) split(handed, now time.Time, gate time.Duration) (time.Duration, LandingPhases) {
	// Round boundaries, then subtract, so the parts add up even for fast landings.
	total := max(0, now.Sub(handed).Round(time.Millisecond))
	before := min(total, max(0, c.start.Sub(handed).Round(time.Millisecond)))
	approval := min(before, max(0, gate.Round(time.Millisecond)))
	verification := min(total-before, max(0, c.verification.Round(time.Millisecond)))
	return total, LandingPhases{Approval: approval, Queue: before - approval, Verification: verification, Merge: total - before - verification}
}

func (l *lander) commitTimed(clock landingClock, tree, head string, q Request, together int, run string, trailers []string) (string, error) {
	// Main's history says who made each piece of work, without a look at its branch.
	work, err := l.repo.work(head, q.SHA)
	if err != nil {
		return "", err
	}
	trailers = append(slices.Clone(trailers), madeBy(work, q.handedBy).trailers()...)
	waited, p := clock.split(q.Time, time.Now(), l.report.GateWait[q.id()])
	p.Retries = min(p.Queue, l.report.Retried[q.id()].Round(time.Millisecond))
	fields := fmt.Sprintf(" approval=%s queue=%s verification=%s merge=%s retries=%s run=%s%s", p.Approval, p.Queue, p.Verification, p.Merge, p.Retries, run, landedBy(l.version, clock.checked))
	return l.repo.makeLanding(tree, head, q, together, trailers, waited, fields)
}

// failedFor adds the time that a run took which failed to what its work has lost that way.
// A run in which nothing failed says nothing about the work, such as one that made way.
func (l *lander) failedFor(a *attempt, began time.Time) {
	if len(a.failed) == 0 {
		return
	}
	took := max(0, time.Since(began))
	retried := maps.Clone(l.report.Retried) // copies of the report share the old one
	if retried == nil {
		retried = map[RequestID]time.Duration{}
	}
	for _, q := range a.work {
		retried[q.id()] += took
	}
	l.report.Retried = retried
}

// Ignore incomplete or inconsistent phase data without losing the overall wait.
func readPhases(entry string, seconds float64) *LandingPhases {
	var p LandingPhases
	fields := map[string]*time.Duration{"approval": &p.Approval, "queue": &p.Queue, "verification": &p.Verification, "merge": &p.Merge}
	var sum time.Duration
	retries := false
	for field := range strings.FieldsSeq(entry) {
		key, value, _ := strings.Cut(field, "=")
		if key == "retries" {
			d, err := time.ParseDuration(value)
			if err != nil || d < 0 || retries {
				return nil
			}
			p.Retries, retries = d, true
		}
		if dest, ok := fields[key]; ok {
			d, err := time.ParseDuration(value)
			if err != nil || d < 0 || dest == nil || sum+d < sum {
				return nil
			}
			*dest = d
			fields[key] = nil
			sum += d
		}
	}
	for _, dest := range fields {
		if dest != nil {
			return nil
		}
	}
	if sum.Seconds() != seconds || p.Retries > p.Queue {
		return nil
	}
	return &p
}
