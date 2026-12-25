package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
)

// Run is one go at landing some work: that work is merged into Base, checked once, and then
// it lands or it doesn't. Whatever happens in it says which run that was. It is still the
// same run if a lone failure is tried again to make sure, or if other work overtakes it.
type Run struct {
	ID string `json:"id"`
	// From is the run that failed and was split into this one and others.
	From string `json:"from,omitempty"`
	Base string `json:"base"`
}

// How a run ended that didn't land anything.
const (
	RunPassed      = "passed"      // it was beside what was landing, and its work lands in another run
	RunSplit       = "split"       // to find out which of the work is to blame
	RunFailed      = "failed"      // there was only one piece of work
	RunStopped     = "stopped"     // its checks fail without the work too, so the line stopped
	RunPostponed   = "postponed"   // it has to be tried again, and Why has the reason
	RunInterrupted = "interrupted" // trib had to stop, or couldn't go on
)

func (l *lander) newRun(from, base string) Run {
	if l.nextRunID != nil {
		return Run{ID: l.nextRunID(l.branch), From: from, Base: base}
	}
	id := make([]byte, 6)
	rand.Read(id)
	return Run{ID: hex.EncodeToString(id), From: from, Base: base}
}

// ending is what there is to say about the end of a run that landed nothing.
func (a *attempt) ending() Event {
	q := a.work[0]
	return Event{Kind: RunEnded, Commit: q.SHA, Branch: q.Branch, Title: q.Title, By: q.Author, Among: len(a.work),
		Run: a.run.ID, From: a.run.From, Base: a.run.Base, Checks: names(a.failed), Why: a.why}
}

// endRun writes down why a run didn't land anything. If it did, the commits say so.
func (l *lander) endRun(ctx context.Context, a *attempt, err error) {
	if a.landed || a.overtaken || len(a.work) == 0 {
		return // it landed, goes on, or never got to check anything
	}
	e := a.ending()
	switch {
	case err != nil || ctx.Err() != nil:
		e.State = RunInterrupted
		if ctx.Err() == nil {
			e.Why = err.Error()
		}
	case a.stopped != nil:
		e.State = RunStopped
	case a.why == "":
		e.State, e.Why = RunPostponed, a.later
	case len(a.work) > 1:
		e.State = RunSplit
	case a.probe != nil && a.probe.second != nil:
		e.State, e.Why = RunPostponed, a.why+a.probe.why
	default:
		e.State = RunFailed
	}
	l.events.record(e)
}
