// Package scheduler orders checks and decides which can give way to others.
package scheduler

import "time"

type Priority struct {
	Rank           int  // stage order, starting at zero
	Urgent         bool // gets the next free worker: a hotfix, or what a hand-back waits for
	Aside          bool // nobody is waiting for the result
	Behind         bool // later stage that gives way to landing and environments
	Beside         bool // a group of work that is tried next to what is landing
	Speculative    bool // expendable work on an idle worker
	TypicalSeconds float64
}

// Before breaks ties between jobs that both fit. Prefer long checks within
// a stage so the last free worker is less likely to delay the whole stage.
func (p Priority) Before(other Priority) bool {
	if p.Urgent != other.Urgent {
		return p.Urgent
	}
	if p.Aside != other.Aside {
		return other.Aside
	}
	if p.Rank != other.Rank {
		return p.Rank < other.Rank
	}
	if p.Beside != other.Beside {
		return other.Beside
	}
	return p.TypicalSeconds > other.TypicalSeconds
}

// First identifies work required for landing.
func (p Priority) First() bool { return p.Rank == 0 && !p.Aside && !p.Behind }

type Level int

const (
	Foreground Level = iota
	LaterStage
	Background
	Preview
)

// Level determines preemption, independently of the order among jobs that fit.
func (p Priority) Level() Level {
	switch {
	case p.Speculative:
		return Preview
	case p.Aside:
		return Background
	case p.Behind:
		return LaterStage
	default:
		return Foreground
	}
}

func (l Level) StopCost() int { return int(Preview - l) }

// Yields limits how long ordinary checks can be starved by new work.
func (l Level) Yields(age, patience time.Duration) bool {
	return l == Preview || l > Foreground && age < patience
}
