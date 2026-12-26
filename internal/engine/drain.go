package engine

import (
	"context"
	"maps"
	"slices"
	"time"
)

// turn lets a landing that is already running finish within the configured
// grace period. The rest of Watch still sees cancellation immediately.
func (l *lander) turn(ctx context.Context, ref string) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if l.drain <= 0 {
		return l.next(ctx, ref)
	}
	batch, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
		case <-batch.Done():
			return
		}
		timer := time.NewTimer(l.drain)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-batch.Done():
		}
	}()
	return l.next(batch, ref)
}

// Persist only successful checks from the interrupted attempt. Nothing here
// is a queue decision. Rebuild the merge and re-evaluate policy on restart.
type interruptedBatch struct {
	At       time.Time                     `json:"at"`
	Tree     string                        `json:"tree"`
	Requests []RequestID                   `json:"requests"`
	Passed   map[EvidenceKey]time.Duration `json:"passed"`
	On       map[EvidenceKey]Platform      `json:"on,omitempty"`
}

func batchIDs(work []Request) []RequestID {
	ids := make([]RequestID, len(work))
	for i, q := range work {
		ids[i] = q.id()
	}
	return ids
}

func (l *lander) saveChecks(a *attempt, checks []plannedCheck) {
	if l.hotfix != "" || l.clean {
		return
	}
	saved := &interruptedBatch{At: time.Now(), Tree: a.tree, Requests: batchIDs(a.work), Passed: map[EvidenceKey]time.Duration{}, On: map[EvidenceKey]Platform{}}
	for _, c := range checks {
		if p, ok := l.history.passed[c.key]; ok && !l.doubts(c) && len(p.muted) == 0 {
			saved.Passed[c.key], saved.On[c.key] = p.took, p.on
		}
	}
	if len(saved.Passed) > 0 {
		l.report.Interrupted = saved
	}
}

func (l *lander) recoverChecks(a *attempt, checks []plannedCheck) {
	saved := l.report.Interrupted
	l.report.Interrupted = nil
	if saved == nil || l.clean || l.hotfix != "" || saved.Tree != a.tree || !slices.Equal(saved.Requests, batchIDs(a.work)) {
		return
	}
	if age := time.Since(saved.At); age < 0 || age > 30*time.Minute {
		return
	}
	l.recovered = maps.Clone(l.recovered) // copies of the lander share the old one
	if l.recovered == nil {
		l.recovered = map[EvidenceKey]bool{}
	}
	for _, c := range checks {
		if took, ok := saved.Passed[c.key]; ok && took >= 0 && !l.doubts(c) {
			l.history.recordPass(c.key, pastPass{took: took, on: saved.On[c.key]})
			l.recovered[c.key] = true
		}
	}
}
