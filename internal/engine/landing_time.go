package engine

import (
	"fmt"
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
}

type landingClock struct {
	start        time.Time // beginning of the final batch attempt
	verification time.Duration
}

func (c landingClock) split(handed, now time.Time, gate time.Duration) (time.Duration, LandingPhases) {
	// Round boundaries, then subtract, so the parts add up even for fast landings.
	total := max(0, now.Sub(handed).Round(time.Millisecond))
	before := min(total, max(0, c.start.Sub(handed).Round(time.Millisecond)))
	approval := min(before, max(0, gate.Round(time.Millisecond)))
	verification := min(total-before, max(0, c.verification.Round(time.Millisecond)))
	return total, LandingPhases{approval, before - approval, verification, total - before - verification}
}

func (l *lander) commitTimed(clock landingClock, tree, head string, q Request, together int, run string, trailers []string) (string, error) {
	// Main's history says who made each piece of work, without a look at its branch.
	work, err := l.repo.work(head, q.SHA)
	if err != nil {
		return "", err
	}
	trailers = append(slices.Clone(trailers), madeBy(work, q.handedBy).trailers()...)
	waited, p := clock.split(q.Time, time.Now(), l.report.GateWait[q.id()])
	fields := fmt.Sprintf(" approval=%s queue=%s verification=%s merge=%s run=%s", p.Approval, p.Queue, p.Verification, p.Merge, run)
	return l.repo.makeLanding(tree, head, q, together, trailers, waited, fields)
}

// Ignore incomplete or inconsistent phase data without losing the overall wait.
func readPhases(entry string, seconds float64) *LandingPhases {
	var p LandingPhases
	fields := map[string]*time.Duration{"approval": &p.Approval, "queue": &p.Queue, "verification": &p.Verification, "merge": &p.Merge}
	var sum time.Duration
	for field := range strings.FieldsSeq(entry) {
		key, value, _ := strings.Cut(field, "=")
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
	if sum.Seconds() != seconds {
		return nil
	}
	return &p
}
