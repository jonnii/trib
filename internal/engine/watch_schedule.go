package engine

import (
	"errors"
	"time"
)

// A failed check is a result. Only trouble obtaining a result backs off.
func verificationWait(every, previous time.Duration, err error) time.Duration {
	if err == nil || errors.Is(err, ErrChecksFailed) {
		return every
	}
	return max(every, min(previous*2, maxRetry))
}

type watchSchedule struct {
	every    time.Duration
	wait     time.Duration // actual delay selected for the previous round
	landWait time.Duration
	poll     time.Duration
}

func newWatchSchedule(every time.Duration) watchSchedule {
	return watchSchedule{every: every, wait: every, poll: min(every, time.Second)}
}

// next combines verification and landing delays. Poll more frequently
// after startup or a landing when push notifications are unavailable.
func (s *watchSchedule) next(verifyErr, landErr error, more, poll bool) (verifyWait, wait time.Duration) {
	verifyWait = verificationWait(s.every, s.wait, verifyErr)
	s.wait = verifyWait
	if landErr != nil {
		s.landWait = max(s.every, min(s.landWait*2, maxRetry))
		s.wait = max(s.wait, s.landWait)
		return verifyWait, s.wait
	}
	s.landWait = 0
	if more {
		if verifyErr == nil || errors.Is(verifyErr, ErrChecksFailed) {
			s.wait = 0
		} else {
			s.wait = min(s.wait, s.every)
		}
	}
	if poll && verifyErr == nil {
		if more {
			s.poll = min(s.every, time.Second)
		} else {
			s.wait = min(s.wait, s.poll)
			s.poll = min(s.every, 2*s.poll)
		}
	}
	return verifyWait, s.wait
}
