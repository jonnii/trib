// Package engine verifies commits and manages the landing queue.
package engine

import (
	"io"
	"time"

	"github.com/jonnii/trib/internal/config"
)

type Config = config.Config
type Check = config.Check
type Stage = config.Stage

// Options controls local execution and the watcher's maintenance tasks.
type Options struct {
	BudgetLocal                      bool
	Jobs                             int
	Ahead                            bool // Watch tries the next batch on top of the one that runs, on idle workers
	AheadMin                         int  // fewest requests to try ahead of their turn
	Batch                            int  // maximum requests per landing, negative for unlimited
	SplitConcurrency                 int  // maximum concurrent runs during failure isolation
	CheckUser                        string
	With                             []string // a command that runs the shell of each check
	Local, Revert, Quarantine, Clean bool
	CleanEvery, Drain                time.Duration
}

// Open creates an engine for the repository containing dir.
func Open(dir string, out io.Writer, opts Options) (*Trib, error) {
	repo, err := openRepo(dir)
	if err != nil {
		return nil, err
	}
	backend := newLocal(repo, opts.Jobs)
	if opts.BudgetLocal {
		backend.budget, err = localBudget()
		if err != nil {
			return nil, err
		}
	}
	if opts.CheckUser != "" {
		if backend.as, err = lookupAccount(opts.CheckUser); err != nil {
			return nil, err
		}
	}
	backend.with = opts.With
	t := newTrib(repo, backend, out)
	t.local, t.reverts, t.quarantines = opts.Local, opts.Revert, opts.Quarantine
	t.clean, t.schedule.interval = opts.Clean, opts.CleanEvery
	t.drain = opts.Drain
	t.aheadMin = opts.AheadMin
	t.batchSize = opts.Batch
	t.together, t.ahead = opts.SplitConcurrency, opts.Ahead
	t.by = makerHere()
	return t, nil
}

// watchTask shares the watcher's communication channels. Each task starts
// with its own cache, reporting and verification state.
func (t *Trib) watchTask(backend Backend) *Trib {
	task := newTrib(t.repo, backend, t.out)
	task.events, task.page, task.nextRunID, task.tests, task.mutes = t.events, t.page, t.nextRunID, t.tests, t.mutes
	task.environments, task.makers = t.environments, t.makers
	return task
}

// independentChecks starts an investigation without reusing passes.
// The reporter knows which evidence is in doubt.
func (t *Trib) independentChecks(backend Backend) *Trib {
	side := newTrib(t.repo, backend, t.out)
	side.live, side.limits, side.mutes = t.live, t.limits, t.mutes
	side.makers = t.makers
	return side
}

// parallelChecks snapshots history before the goroutine starts. Only the
// input cache, test book and reporter can be updated by both runs.
func (t *Trib) parallelChecks(backend Backend) *Trib {
	side := t.independentChecks(backend)
	side.clean, side.inputs, side.tests = t.clean, t.inputs, t.tests
	side.history = t.history.forGroup()
	return side
}

// snapshotReader can inspect a private ref view without running checks or
// publishing reports.
func (t *Trib) snapshotReader() *Trib {
	return &Trib{repo: t.repo, inputs: t.inputs, usual: t.usual, mutes: t.mutes, live: t.live, local: t.local}
}
