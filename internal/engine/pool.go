package engine

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

// Other is how a worker says that it takes every kind of work that it doesn't name.
const Other = "other"

const (
	workQuiet  = 30 * time.Second // how long a worker can say nothing before its job goes to another
	workBeat   = 3 * time.Second  // how often it says that it is still there
	workSpeak  = time.Second      // how often it passes on what a job printed
	workCall   = 10 * time.Second // how long it says how a job goes in one call, well below workQuiet
	nextWait   = 25 * time.Second // how long it waits for a job before it asks again
	mostLosses = 2                // how many workers a job may take down with it
	mostErrors = 2                // how many times workers may fail to run it
)

// Pool is a backend that hands jobs to workers on other machines. They connect to it, so
// it doesn't have to know where they are or how many there will be. They get the commits from
// it too, so they need no access to the remote, and what they check doesn't have to be there.
type Pool struct {
	repo     Repo
	out      io.Writer
	password string
	quiet    time.Duration
	patience time.Duration         // how long a job gives way to what has to pass to land
	scale    func(context.Context) // starts and stops workers, if something can

	mu        sync.Mutex
	waiting   []*task // in the order they came
	running   map[attemptID]*task
	workers   map[string]*poolWorker
	questions map[attemptID]*enquiry // until they are answered
	since     map[CheckName]string   // when what earlier runs of a check left was last given up, by check
	warm      map[CheckName]string   // the worker that last ran a check
	news      chan struct{}          // has something when status says something else than before
	wanted    *int                   // how many workers there should be, if that changes
	most      int                    // how many there can be, if that changes
	batches   int                    // how many batches of work are tried at once
}

// An attemptID belongs to one assignment. Retrying a task gives it a new ID.
type attemptID string

// task is a job that somebody waits for.
type task struct {
	job    Job
	ctx    context.Context
	ended  chan outcome
	came   time.Time
	queued time.Time     // the last time
	given  time.Time     // to its worker
	took   time.Duration // to find a worker

	id     attemptID // of this attempt
	worker *poolWorker
	lane   string // what it counts as there
	silent *time.Timer
	stop   func() // makes the worker give up on it, once that has said something about it
	errs   int
	lost   map[string]time.Time // the workers that went away with it, and when
}

type outcome struct {
	res    Result
	output []byte
	err    error
}

func newPool(repo Repo, password string, out io.Writer) *Pool {
	return &Pool{repo: repo, password: password, out: out, quiet: workQuiet, patience: maxBehind,
		running: map[attemptID]*task{}, workers: map[string]*poolWorker{}, since: map[CheckName]string{},
		warm: map[CheckName]string{}, questions: map[attemptID]*enquiry{}, news: make(chan struct{}, 1)}
}

// Run waits until a worker has an answer. If a worker goes away, another one gets the job.
func (p *Pool) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	return p.runQueued(ctx, job, out, nil)
}

func (p *Pool) runQueued(ctx context.Context, job Job, out io.Writer, queued chan<- struct{}) (res Result, err error) {
	t := &task{job: job, ctx: ctx, ended: make(chan outcome, 1), came: time.Now(), queued: time.Now()}
	p.mu.Lock()
	if job.Forget {
		p.since[job.Check] = time.Now().Format(time.RFC3339Nano)
	}
	p.put(t)
	p.mu.Unlock()
	if queued != nil {
		close(queued)
	}
	notice := time.NewTimer(p.quiet)
	defer notice.Stop()
	patience := time.NewTimer(p.patience)
	defer patience.Stop()
	for {
		select {
		case o := <-t.ended:
			o.res.Queue += t.took
			if o.err == nil {
				_, o.err = out.Write(o.output)
			}
			return o.res, o.err
		case <-patience.C:
			p.mu.Lock()
			if t.job.Level() > scheduler.Foreground {
				for _, w := range p.workers {
					p.offer(w) // it can run next to others now
				}
			}
			p.mu.Unlock()
		case <-notice.C:
			if p.unserved(t) {
				why := fmt.Sprintf("%s waits, because no worker takes %s%s", job.Check, job.Kind, wants(job))
				fmt.Fprintln(p.out, why)
				if job.Waits != nil {
					job.Waits(why)
				}
			}
		case <-job.Hurry:
			job.Hurry = nil
			p.hurry(t)
		case <-ctx.Done():
			p.mu.Lock()
			defer p.mu.Unlock()
			p.free(t)
			p.waiting = slices.DeleteFunc(p.waiting, func(o *task) bool { return o == t })
			return res, ctx.Err()
		}
	}
}

// hurry makes a job that nobody waited for as urgent as others.
func (p *Pool) hurry(t *task) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t.job.Aside = false
	if at := slices.Index(p.waiting, t); at >= 0 {
		p.waiting = slices.Delete(p.waiting, at, at+1)
		p.put(t)
	}
}

// unserved says whether a job waits for a kind of worker that there isn't.
func (p *Pool) unserved(t *task) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return t.worker == nil && !p.served(t.job)
}

// lose ignores a timeout or broken connection from an earlier assignment.
func (p *Pool) lose(id attemptID, blame bool, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.running[id]; t != nil {
		p.retry(t, blame, why)
	}
}

// retry puts a job back after its worker went away, unless it did that too often.
// Workers heard from again do not count, as only the connection went away.
// The caller holds the pool lock.
func (p *Pool) retry(t *task, blame bool, why string) {
	if t.ctx.Err() != nil {
		return
	}
	name := t.worker.Name
	if t.job.Step {
		p.free(t)
		t.ended <- outcome{err: fmt.Errorf("nobody can tell how it ended: worker %s had it, and %s", name, why)}
		return
	}
	fmt.Fprintf(p.out, "  lost  %-12s on %s, %s\n", t.job.Check, name, why)
	p.free(t)
	gone := 0
	if blame {
		if t.lost == nil {
			t.lost = map[string]time.Time{}
		}
		t.lost[name] = time.Now()
		for name, at := range t.lost {
			if w := p.workers[name]; w == nil || !w.seen.After(at) {
				gone++
			}
		}
	}
	if gone >= mostLosses {
		t.ended <- outcome{output: fmt.Appendf(nil, "%d workers went away while they ran this, so it may be what stops them, for example by using all memory\n", gone),
			res: Result{Note: "its workers went away"}}
		return
	}
	t.queued = time.Now()
	if t.job.Turn != nil {
		t.job.Turn(false)
	}
	p.put(t)
}
