package engine

// checkEvent says what happened to a check, if anything did.
func checkEvent(was, now CheckStatus) (e Event, ok bool) {
	if was.State == now.State && was.Evidence == now.Evidence {
		return e, false
	}
	e = Event{Check: now.Name}
	switch {
	case now.State == CheckStateRunning:
		e.Kind = CheckStarted
	case now.State == CheckStateFailed:
		e.Kind, e.Seconds, e.Tests = CheckFailed, now.Seconds, now.Tests
	case now.State == CheckStatePassed && (now.Evidence != "" || now.Reused):
		e.Kind, e.Evidence = CheckSkipped, now.Evidence
	case now.State == CheckStatePassed:
		e.Kind, e.Seconds, e.Muted = CheckPassed, now.Seconds, now.Muted
	default:
		return e, false
	}
	return e, true
}

// CheckStatus reconstructs the progress recorded by checkEvent. A retry
// starts a new attempt, and a skip is a pass backed by earlier evidence.
func (e *Event) CheckStatus() (CheckStatus, bool) {
	c := CheckStatus{Name: e.Check, Seconds: e.Seconds}
	switch e.Kind {
	case CheckStarted:
		started := e.Time
		c.State, c.Started = CheckStateRunning, &started
	case CheckPassed:
		c.State, c.Muted = CheckStatePassed, e.Muted
	case CheckSkipped:
		c.State, c.Evidence, c.Reused = CheckStatePassed, e.Evidence, e.Evidence == ""
	case CheckFailed:
		c.State, c.Tests = CheckStateFailed, e.Tests
	default:
		return CheckStatus{}, false
	}
	return c, true
}

// ranCheck excludes reused passes from the cost of completed checks.
func (k EventKind) ranCheck() bool {
	return k == CheckPassed || k == CheckFailed
}

// failedRun counts both a batch that had to be split and a single failure.
// Stopped, postponed and interrupted runs do not establish a failure.
func failedRun(state string) bool {
	return state == RunFailed || state == RunSplit
}
