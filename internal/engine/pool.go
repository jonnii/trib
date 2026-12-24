package engine

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

// Other is how a worker says that it takes every kind of work that it doesn't name.
const Other = "other"

const (
	workQuiet  = 30 * time.Second // how long a worker can say nothing before its job goes to another
	workBeat   = 3 * time.Second  // how often it says that it is still there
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

	mu      sync.Mutex
	waiting []*task // in the order they came
	running map[attemptID]*task
	workers map[string]*poolWorker
	since   map[string]string // when what earlier runs of a check left was last given up, by check
	warm    map[string]string // the worker that last ran a check
	news    chan struct{}     // has something when status says something else than before
	wanted  *int              // how many workers there should be, if that changes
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
		running: map[attemptID]*task{}, workers: map[string]*poolWorker{}, since: map[string]string{},
		warm: map[string]string{}, news: make(chan struct{}, 1)}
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
				fmt.Fprintf(p.out, "%s waits, because no worker takes %s\n", job.Check, job.Kind)
			}
		case <-ctx.Done():
			p.mu.Lock()
			defer p.mu.Unlock()
			p.free(t)
			p.waiting = slices.DeleteFunc(p.waiting, func(o *task) bool { return o == t })
			return res, ctx.Err()
		}
	}
}

// unserved says whether a job waits for a kind of worker that there isn't.
func (p *Pool) unserved(t *task) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return t.worker == nil && !p.served(t.job.Kind)
}

// The functions from here to free need the lock.

func (t *task) first() bool         { return t.job.First() }
func (p *Pool) yields(t *task) bool { return t.job.Level().Yields(time.Since(t.came), p.patience) }

// on returns the jobs of a worker that are like that.
func (p *Pool) on(w *poolWorker, like func(*task) bool) (found []*task) {
	for _, t := range p.running {
		if t.worker == w && like(t) {
			found = append(found, t)
		}
	}
	return found
}

// fits says whether a worker can take a job now. A slow check would hold up landing on the
// same machine, so they don't share one, unless the slow one has waited for long enough.
func (p *Pool) fits(t *task, w *poolWorker) bool {
	switch {
	case w.asks == nil || !w.room(t.job.Kind), t.job.Speculative && (w.busy > 0 || w.closing):
		return false
	case p.yields(t):
		return len(p.on(w, (*task).first)) == 0
	case t.first():
		return len(p.on(w, p.yields)) == 0
	}
	return true
}

// clear stops jobs that give way to one that found no room, on the worker where that takes
// the fewest and the least urgent ones.
func (p *Pool) clear(t *task) {
	var stops []*task
	cost := func(jobs []*task) (sum int) {
		for _, o := range jobs {
			sum += o.job.Level().StopCost()
		}
		return sum
	}
	for _, w := range p.workers {
		if _, ok := w.lane(t.job.Kind); !ok || !p.open(w) {
			continue
		}
		here := p.on(w, func(o *task) bool { return p.yields(o) && o.job.Level() > t.job.Level() })
		if t.first() {
			if len(here) == 0 {
				return // this one will have room soon, without stopping anything
			}
		} else {
			if w.room(t.job.Kind) {
				return // it is only about to ask
			}
			// One is enough, if that makes room.
			lane, _ := w.lane(t.job.Kind)
			here = slices.DeleteFunc(here, func(o *task) bool {
				return w.busy > w.Most || w.running[lane] >= w.Take[lane] && o.lane != lane
			})
			if len(here) == 0 {
				continue
			}
			here = []*task{slices.MaxFunc(here, func(a, b *task) int { return cmp.Compare(a.job.Level(), b.job.Level()) })}
		}
		if stops == nil || cost(here) < cost(stops) {
			stops = here
		}
	}
	for _, o := range stops {
		if o.stop != nil {
			o.stop()
		}
		p.free(o)
	}
	for _, o := range stops {
		o.queued = time.Now()
		if o.job.Turn != nil {
			o.job.Turn(false)
		}
		p.put(o)
	}
}

// tell lets whoever reports the status know that it changed.
func (p *Pool) tell() {
	select {
	case p.news <- struct{}{}:
	default:
	}
}

// put gives a job to a worker that waits for one, or else keeps it until one has room.
func (p *Pool) put(t *task) {
	var best *poolWorker
	for _, w := range p.workers {
		if !p.fits(t, w) {
			continue
		}
		// The emptiest is best, and among those the one that ran it last, for what that left.
		if best == nil || w.busy < best.busy || w.busy == best.busy && w.Name == p.warm[t.job.Check] {
			best = w
		}
	}
	if t.job.Speculative && (best == nil || len(p.waiting) > 0 || !t.given.IsZero()) {
		// Never queue, displace a real job, or restart a preempted preview.
		t.ended <- outcome{err: context.Canceled}
		return
	}
	if best == nil {
		p.waiting = append(p.waiting, t)
		p.tell()
		p.clear(t)
		return
	}
	p.give(t, best)
}

// offer finds a job for a worker that waits for one.
func (p *Pool) offer(w *poolWorker) {
	if w.asks == nil {
		return
	}
	at := -1
	for i, t := range p.waiting {
		if p.fits(t, w) && (at < 0 || t.job.Before(p.waiting[at].job.Priority)) {
			at = i
		}
	}
	if at >= 0 {
		t := p.waiting[at]
		p.waiting = slices.Delete(p.waiting, at, at+1)
		p.give(t, w)
	}
}

func (p *Pool) give(t *task, w *poolWorker) {
	t.id, t.worker, t.stop, t.given = attemptID(rand.Text()), w, nil, time.Now()
	p.tell()
	if t.job.Turn != nil {
		t.job.Turn(true)
	}
	t.took += time.Since(t.queued)
	t.lane, _ = w.lane(t.job.Kind)
	w.busy++
	w.running[t.lane]++
	p.running[t.id] = t
	p.warm[t.job.Check] = w.Name
	w.asks <- t.id
	w.asks = nil
	// If the worker never got it, that isn't the job's fault.
	id := t.id
	t.silent = time.AfterFunc(p.quiet, func() { p.lose(id, false, "never started") })
}

// free takes a job away from the worker that has it.
func (p *Pool) free(t *task) {
	if t.worker == nil {
		return
	}
	w := t.worker
	t.silent.Stop()
	p.tell()
	delete(p.running, t.id)
	w.busy--
	w.running[t.lane]--
	t.worker, t.id = nil, ""
	p.offer(w)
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

// PoolStatus is what workers there are, and what waits for one.
type PoolStatus struct {
	Workers []WorkerStatus `json:"workers"`
	Wanted  *int           `json:"wanted,omitempty"`   // how many there should be, if that changes
	Waiting map[string]int `json:"waiting,omitempty"`  // jobs, by kind
	NoTaker []string       `json:"no_taker,omitempty"` // kinds that wait and that no worker takes
	Next    []PoolJob      `json:"next,omitempty"`     // the jobs that wait, in the order they came, but not all of many
}

// PoolJob is a job that runs on a worker or waits for one.
type PoolJob struct {
	Check  string    `json:"check"`
	Kind   string    `json:"kind"`
	Commit string    `json:"commit,omitempty"` // unless the check only gets some of its files
	Aside  bool      `json:"aside,omitempty"`  // nobody waits for the answer
	Since  time.Time `json:"since"`            // when it started, or began to wait
}

// mostNext is how many of the jobs that wait the status names.
const mostNext = 20

func (t *task) status(since time.Time) PoolJob {
	j := PoolJob{Check: t.job.Check, Kind: t.job.Kind, Commit: t.job.Commit, Aside: t.job.Aside, Since: since}
	if t.job.Files != nil {
		j.Commit = ""
	}
	return j
}

// WorkerStatus is one of them.
type WorkerStatus struct {
	Offer
	Running map[string]int `json:"running,omitempty"`
	Jobs    []PoolJob      `json:"jobs,omitempty"` // the same ones, longest first
}

func (p *Pool) changes() <-chan struct{} { return p.news }

func (p *Pool) status() *PoolStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &PoolStatus{Workers: []WorkerStatus{}, Wanted: p.wanted}
	jobs := map[*poolWorker][]PoolJob{}
	for _, t := range p.running {
		jobs[t.worker] = append(jobs[t.worker], t.status(t.given))
	}
	for _, w := range p.workers {
		if p.here(w) {
			slices.SortFunc(jobs[w], func(a, b PoolJob) int { return a.Since.Compare(b.Since) })
			running := maps.Clone(w.running)
			maps.DeleteFunc(running, func(_ string, n int) bool { return n == 0 })
			s.Workers = append(s.Workers, WorkerStatus{w.Offer, running, jobs[w]})
		}
	}
	slices.SortFunc(s.Workers, func(a, b WorkerStatus) int { return cmp.Compare(a.Name, b.Name) })
	for _, t := range p.waiting {
		if len(s.Next) < mostNext {
			s.Next = append(s.Next, t.status(t.queued))
		}
		if s.Waiting == nil {
			s.Waiting = map[string]int{}
		}
		if s.Waiting[t.job.Kind]++; s.Waiting[t.job.Kind] == 1 && !p.served(t.job.Kind) {
			s.NoTaker = append(s.NoTaker, t.job.Kind)
		}
	}
	return s
}

func (s *PoolStatus) String() string {
	var b bytes.Buffer
	if len(s.Workers) == 0 {
		b.WriteString("no workers are connected\n")
	}
	for _, w := range s.Workers {
		fmt.Fprintf(&b, "%s takes %s", w.Name, w.Offer)
		if len(w.Running) > 0 {
			fmt.Fprintf(&b, "; runs %s", counts(w.Running))
		}
		b.WriteString("\n")
	}
	if s.Wanted != nil && *s.Wanted != len(s.Workers) {
		fmt.Fprintf(&b, "there should be %s\n", plural(*s.Wanted, "worker"))
	}
	if len(s.Waiting) > 0 {
		fmt.Fprintf(&b, "waiting for a worker: %s\n", counts(s.Waiting))
	}
	if len(s.NoTaker) > 0 {
		fmt.Fprintf(&b, "no worker takes %s\n", strings.Join(s.NoTaker, ", "))
	}
	return b.String()
}

func (o Offer) String() string { return fmt.Sprintf("%s, at most %d at once", counts(o.Take), o.Most) }

func counts(n map[string]int) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(n)) {
		parts = append(parts, fmt.Sprintf("%s=%d", k, n[k]))
	}
	return strings.Join(parts, ",")
}
