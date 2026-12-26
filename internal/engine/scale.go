package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	cfg "github.com/jonnii/trib/internal/config"
)

const (
	scaleEvery = 5 * time.Second
	scaleAfter = 15 * time.Second // how long a check waits before it is worth another worker
	scaleIdle  = 5 * time.Minute  // how long capacity must go unused before giving it up
	scaleAgain = time.Minute      // how often the adapter hears the number, in case a worker is gone
	scaleSlow  = 5 * time.Minute  // how long a new worker can take to show up
)

// Scale says how many workers there may be.
type Scale struct{ Min, Max int }

// ParseScale reads a range such as 1-4.
func ParseScale(s string) (Scale, error) {
	low, high, ok := strings.Cut(s, "-")
	least, err1 := strconv.Atoi(low)
	most, err2 := strconv.Atoi(high)
	if !ok || err1 != nil || err2 != nil || least < 0 || most < max(least, 1) {
		return Scale{}, fmt.Errorf("-scale needs the fewest and the most workers, such as 1-4, and not %q", s)
	}
	return Scale{least, most}, nil
}

// load is what a pool has to do and what it has for that.
type load struct {
	workers  int
	each     int  // how many checks one of them runs at once
	busy     int  // workers running checks, regardless of how many each runs
	draining bool // a departing worker is still finishing a check
	pending  bool // a new check or merge question, even before it can cause scale-up
	waiting  int  // checks that have waited for a while and that another worker would help
	aside    bool // there is something that nobody waits for
	asks     bool // there is a step that only answers something, which comes back all the time
}

// scaler works out how many workers there should be. It knows nothing of how they come and
// go: something else starts and stops them, and they show up by connecting.
type scaler struct {
	Scale
	want       int
	since      time.Time // when it last wanted more
	used       time.Time // when there was last something to do
	canDrain   bool      // the adapter can let checks finish during a resize
	spareSince time.Time // when the work first fit on half the workers
	asked      time.Time // when there was last a question for a step
}

// decide returns how many workers there should be now. More come only once those it wanted
// before are there, so that a slow start doesn't look like a lack of workers.
func (s *scaler) decide(now time.Time, l load) int {
	least := s.Min
	if s.since.IsZero() {
		s.since = now // those that there should be at least are on their way
	}
	pending := l.waiting > 0 || l.aside || l.pending || l.draining
	if l.asks {
		s.asked = now
	}
	// Such questions keep one worker, but never more.
	if !s.asked.IsZero() && now.Sub(s.asked) < scaleIdle {
		least = max(least, 1)
	}
	if s.used.IsZero() || l.busy > 0 || pending {
		s.used = now
	}
	s.want = min(max(s.want, least), s.Max)

	// Count occupied machines, since two checks may need separate workers
	// even if each has two slots. Wait for each rollout to settle before
	// measuring the next step. A completely idle pool goes straight to Min.
	half := max(least, s.want-s.want/2)
	switch {
	case !s.canDrain || pending || l.workers != s.want || l.busy > half || half >= s.want:
		s.spareSince = time.Time{}
	case s.spareSince.IsZero():
		s.spareSince = now
	}

	switch {
	case l.waiting > 0 && (l.workers >= s.want || now.Sub(s.since) > scaleSlow):
		each := max(l.each, 1)
		if more := min(max(l.workers, s.want)+(l.waiting+each-1)/each, s.Max); more > s.want {
			s.want, s.since = more, now
		}
	case l.aside && s.want == 0:
		s.want, s.since = 1, now
	case now.Sub(s.used) >= scaleIdle:
		s.want = least
	case l.busy > 0 && !s.spareSince.IsZero() && now.Sub(s.spareSince) >= scaleIdle:
		s.want = half
		s.spareSince = time.Time{}
	}
	return s.want
}

// load looks at what there is to do. A check of a kind that none of the workers take doesn't
// count, because another one like them wouldn't either.
func (p *Pool) load() (l load) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l.pending = len(p.questions) > 0
	asks := map[*poolWorker]int{}
	for _, t := range p.running {
		if t.job.Asks && t.worker != nil {
			asks[t.worker]++
			l.asks = true
		}
	}
	for _, w := range p.workers {
		if w.closing && w.busy > 0 {
			l.draining = true
		}
		if p.open(w) {
			l.workers++
			if w.busy > asks[w] {
				l.busy++
			}
			l.each = max(l.each, w.Most)
		}
	}
	for _, t := range p.waiting {
		switch {
		case l.workers > 0 && !p.served(t.job):
		case t.job.Asks:
			l.asks = true
		case t.job.Aside:
			l.aside = true
		case l.workers == 0 || time.Since(t.queued) >= scaleAfter:
			l.waiting++
		default:
			l.pending = true
		}
	}
	return l
}

// Scale has an adapter start and stop workers, as many as there is work for.
func (t *Trib) Scale(name string, scale Scale) error {
	pool, ok := t.backend.(*Pool)
	if !ok {
		return fmt.Errorf("-scale needs -workers")
	}
	if !cfg.ValidName(name) {
		return fmt.Errorf("-scale-with needs the name of an adapter, in lowercase letters, digits, - or _, and not %q", name)
	}
	pool.most = scale.Max
	pool.scale = func(ctx context.Context) {
		pool.keep(ctx, scale, func(want int) (adapter.WorkersAnswer, error) {
			var answer adapter.WorkersAnswer
			err := t.repo.askAdapter(ctx, "trib-workers-"+name, adapter.WorkersRequest{Version: adapter.Version, Ask: "workers", Want: want}, &answer,
				WorkPasswordVariable+"="+pool.password)
			return answer, err
		})
	}
	return nil
}

// startScaling returns a shutdown function that waits for the last adapter
// call to finish before Watch releases the pool.
func (p *Pool) startScaling(ctx context.Context) func() {
	if p.scale == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { p.scale(ctx) })
	return func() { cancel(); wg.Wait() }
}

// keep makes sure that there are as many workers as there should be, until ctx is cancelled.
// Those that are there then stay, for the next trib watch.
func (p *Pool) keep(ctx context.Context, scale Scale, ask func(want int) (adapter.WorkersAnswer, error)) {
	// Workers that are still there from before connect first. They may talk to the last trib
	// watch until that ends, and to ask for fewer meanwhile would replace them all for nothing.
	began := time.Now()
	pause(ctx, scaleAfter)
	for ctx.Err() == nil && p.load().workers == 0 && time.Since(began) < scaleAgain {
		pause(ctx, scaleEvery)
	}
	pause(ctx, scaleEvery) // for the others, which come at about the same time
	s := scaler{Scale: scale, want: p.load().workers}
	asked, said, trouble := time.Time{}, -1, ""
	for ctx.Err() == nil {
		l := p.load()
		want := s.decide(time.Now(), l)
		p.mu.Lock()
		p.wanted = &want
		p.mu.Unlock()
		if want != said || time.Since(asked) >= scaleAgain {
			answer, err := ask(want)
			if ctx.Err() != nil {
				return
			}
			s.canDrain = err == nil && answer.CanDrain && answer.Have == want
			// A deployment can refuse a reduction. Measure spare capacity
			// again instead of retrying it a minute later under a new load.
			if want < said && l.busy > 0 && err == nil && answer.Have > want {
				s.want = min(said, answer.Have)
			}
			why := answer.Why
			if err != nil {
				why = err.Error()
			}
			if want != said {
				fmt.Fprintf(p.out, "wants %s\n", plural(want, "worker"))
			}
			if why != trouble && why != "" {
				fmt.Fprintf(p.out, "about starting workers: %s\n", why)
			}
			asked, said, trouble = time.Now(), want, why
		}
		pause(ctx, scaleEvery)
	}
}
