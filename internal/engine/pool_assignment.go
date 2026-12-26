package engine

import (
	"cmp"
	"crypto/rand"
	"slices"
	"time"
)

// The caller holds the pool lock throughout assignment and preemption.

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
	case w.asks == nil || w.closing || !w.room(t.job.Kind) || !w.trusted(t.job):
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
		if _, ok := w.lane(t.job.Kind); !ok || !w.trusted(t.job) || !p.open(w) {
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
	if best == nil {
		p.waiting = append(p.waiting, t)
		p.tell()
		p.clear(t)
		return
	}
	p.give(t, best)
}

// offer finds a question or a job for a worker that waits for one.
func (p *Pool) offer(w *poolWorker) {
	if w.asks == nil || p.question(w) {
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
	t.job.Tape.begin()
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

// spareFor avoids building a successor when no idle worker can take it.
func (p *Pool) spareFor(stage StageName) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.waiting) > 0 {
		return false
	}
	for _, w := range p.workers {
		if !w.closing && w.asks != nil && w.busy == 0 && w.room(stage) {
			return true
		}
	}
	return false
}
