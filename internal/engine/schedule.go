package engine

import (
	"context"
	"math"
	"sync/atomic"
	"time"
)

// verificationRetry tracks consecutive failures of one stage at one commit.
type verificationRetry struct {
	commit      string
	lastFailure time.Time
	attempts    int
	confirmed   bool // failed twice or confirmed by a retry
}

func (r *verificationRetry) record(commit string, now time.Time, confirmed bool) {
	if commit != r.commit {
		r.attempts = 0
	}
	r.commit, r.lastFailure, r.confirmed = commit, now, confirmed
	r.attempts++
}

// An environment can recover on its own. Once a search explains a source
// failure, wait for a different commit.
func (r verificationRetry) delay(environment, explained bool) time.Duration {
	if environment {
		return recheckAfter
	}
	if explained {
		return math.MaxInt64
	}
	return min(recheckAfter<<min(max(0, r.attempts-1), 10), maxRecheck)
}

// The watcher owns the schedule. Only the background check clears running.
type cleanSchedule struct {
	interval      time.Duration
	lastAttempt   time.Time
	deferredSince time.Time
	cancel        context.CancelFunc
	running       atomic.Bool
}

func (s *cleanSchedule) start(ctx context.Context, now time.Time, last CleanCheck, target string) (context.Context, func(), bool) {
	if s.interval <= 0 || last.Commit == target || now.Sub(last.Time) < s.interval || now.Sub(s.lastAttempt) < min(s.interval, maxRetry) || !s.running.CompareAndSwap(false, true) {
		return ctx, nil, false
	}
	s.lastAttempt = now
	if last.Time.After(s.deferredSince) {
		s.deferredSince = time.Time{}
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	return ctx, func() { cancel(); s.running.Store(false) }, true
}

// Yield to foreground work for at most one clean-check interval.
func (s *cleanSchedule) yield(now time.Time) bool {
	if s.cancel == nil || !s.running.Load() {
		return false
	}
	if s.deferredSince.IsZero() {
		s.deferredSince = now
	} else if now.Sub(s.deferredSince) > s.interval {
		return false
	}
	s.cancel()
	s.cancel, s.lastAttempt = nil, time.Time{}
	return true
}
