package engine

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// poolWorker is a worker as the pool sees it. The pool counts what runs there, so that a job
// that ends makes room at once.
type poolWorker struct {
	Offer
	seen    time.Time // when it last asked for a job or said something about one
	busy    int
	running map[string]int
	asks    chan attemptID // where it waits for an attempt ID, or nil
	closing bool           // it only finishes what it has
	done    []PoolDone     // the last jobs that it finished, newest first
}

// mostDone is how many finished jobs of each worker the status names.
const mostDone = 8

func (w *poolWorker) finished(t *task, passed bool) {
	d := PoolDone{PoolJob: t.status(t.given), State: CheckStateFailed, Seconds: time.Since(t.given).Seconds()}
	if passed {
		d.State = CheckStatePassed
	}
	w.done = slices.Insert(w.done, 0, d)
	w.done = w.done[:min(len(w.done), mostDone)]
}

// Offer is what a worker says that it can do.
type Offer struct {
	Name string         `json:"name"`
	Take map[string]int `json:"take"` // how many jobs at once, by kind
	Most int            `json:"most"` // and in all
	// On is what kind of machine it is. Older workers don't say.
	On Platform `json:"on,omitempty"`
	// Merge names the merge tools that it has.
	Merge []string `json:"merge,omitempty"`
	// Steps says that it knows never to run a step twice, and Secrets names what it has for them.
	Steps   bool     `json:"steps,omitempty"`
	Secrets []string `json:"secrets,omitempty"`
}

// lane returns what a kind of job counts as on a worker, and whether it takes them at all.
func (o Offer) lane(kind StageName) (string, bool) {
	if o.Take[string(kind)] > 0 {
		return string(kind), true
	}
	return Other, o.Take[Other] > 0
}

func (w *poolWorker) room(kind StageName) bool {
	lane, ok := w.lane(kind)
	return ok && w.busy < w.Most && w.running[lane] < w.Take[lane]
}

func (p *Pool) served(job Job) bool {
	for _, w := range p.workers {
		if _, ok := w.lane(job.Kind); ok && w.trusted(job) && p.open(w) {
			return true
		}
	}
	return false
}

func (p *Pool) here(w *poolWorker) bool {
	return w.asks != nil || w.busy > 0 || time.Since(w.seen) < p.quiet
}

// open says whether a worker is there and takes more jobs, now or later.
func (p *Pool) open(w *poolWorker) bool { return !w.closing && p.here(w) }

// assignment waits for work without holding the pool lock. The attempt may
// already be over by the time the worker receives its answer.
func (p *Pool) assignment(ctx context.Context, offer Offer) (SentJob, bool) {
	asks := make(chan attemptID, 1)
	worker := p.register(offer, asks)
	var id attemptID
	select {
	case id = <-asks:
	case <-ctx.Done():
	case <-time.After(nextWait):
	}
	return p.collect(worker, asks, id)
}

func (p *Pool) register(offer Offer, asks chan attemptID) *poolWorker {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, old := range p.workers {
		if !p.here(old) && name != offer.Name {
			delete(p.workers, name)
		}
	}
	worker := p.workers[offer.Name]
	if worker == nil {
		worker = &poolWorker{running: map[string]int{}}
		p.workers[offer.Name] = worker
		p.tell()
		fmt.Fprintf(p.out, "worker %s takes %s\n", offer.Name, offer)
	}
	worker.Offer, worker.seen, worker.asks = offer, time.Now(), asks
	p.offer(worker)
	return worker
}

// collect withdraws the offer and accepts any assignment made concurrently
// with cancellation. Look up the attempt, as the task may now belong to
// another worker or even a newer poll from this one.
func (p *Pool) collect(worker *poolWorker, asks chan attemptID, id attemptID) (SentJob, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if worker.asks == asks {
		worker.asks = nil
	}
	if id == "" {
		select {
		case id = <-asks:
		default:
		}
	}
	if q := p.questions[id]; q != nil {
		return SentJob{ID: string(id), Question: &q.SentQuestion}, true
	}
	t := p.running[id]
	if t == nil {
		return SentJob{}, false
	}
	return SentJob{ID: string(id), Since: p.since[t.job.Check], Doubts: t.job.Doubt != nil, Prints: t.job.Tape != nil, Calls: true, Job: t.job.wire()}, true
}
