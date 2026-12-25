package engine

import (
	"bytes"
	"context"
	"fmt"
	"sync"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

// runningChecks shares jobs only while ordinary groups are waiting for them.
type runningChecks struct {
	mu   sync.Mutex
	jobs map[checkExecution]*runningCheck
}

// Evidence identifies equivalent file contents. A job can also see its Git commit,
// worker environment and checkout mode, so use the actual job for sharing.
type checkExecution struct {
	priority                    scheduler.Priority
	check                       CheckName
	kind                        StageName
	commit, command, files, env string
	since                       string
	keep, once, restrictedEnv   bool
}

func executionOf(job Job) checkExecution {
	return checkExecution{
		priority: job.Priority, check: job.Check, kind: job.Kind,
		commit: job.Commit, command: job.Command, files: fmt.Sprintf("%q", job.Files),
		env: fmt.Sprintf("%q", job.Env), restrictedEnv: job.Env != nil,
		since: job.Since, keep: job.Keep, once: job.Once,
	}
}

type runningCheck struct {
	stop      context.CancelFunc
	submitted chan struct{}
	done      chan struct{}
	running   bool
	waiters   map[*checkWaiter]struct{}
	output    bytes.Buffer
	result    Result
	err       error
}

type checkWaiter struct{ turn func(bool) }

func (r *runningChecks) run(ctx context.Context, backend Backend, queue queuedBackend, job Job, output *bytes.Buffer, queued chan struct{}) (Result, error) {
	if err := ctx.Err(); err != nil {
		if queued != nil {
			close(queued)
		}
		return Result{}, err
	}

	key := executionOf(job)
	waiter := &checkWaiter{turn: job.Turn}
	r.mu.Lock()
	current := r.jobs[key]
	if current == nil {
		// Each caller can leave independently. The last one stops the job.
		run, cancel := context.WithCancel(context.WithoutCancel(ctx))
		current = &runningCheck{
			stop: cancel, done: make(chan struct{}), waiters: make(map[*checkWaiter]struct{}),
		}
		if queued != nil {
			current.submitted = make(chan struct{})
		}
		if r.jobs == nil {
			r.jobs = make(map[checkExecution]*runningCheck)
		}
		r.jobs[key] = current
		job.Turn = func(running bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			current.running = running
			for notify := range current.waiters {
				notify.turn(running)
			}
		}
		go func() {
			defer cancel()
			if current.submitted != nil {
				current.result, current.err = queue.runQueued(run, job, &current.output, current.submitted)
			} else {
				current.result, current.err = backend.Run(run, job, &current.output)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.jobs[key] == current {
				delete(r.jobs, key)
			}
			close(current.done)
		}()
	} else if current.running {
		waiter.turn(true)
	}
	current.waiters[waiter] = struct{}{}
	r.mu.Unlock()

	if queued != nil {
		select {
		case <-current.submitted:
		case <-current.done:
		case <-ctx.Done():
		}
		close(queued)
	}

	select {
	case <-current.done:
	case <-ctx.Done():
	}
	r.mu.Lock()
	delete(current.waiters, waiter)
	last := len(current.waiters) == 0 && r.jobs[key] == current
	if last {
		delete(r.jobs, key)
		current.stop()
	}
	r.mu.Unlock()
	if last {
		<-current.done
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	output.Write(current.output.Bytes())
	return current.result, current.err
}
