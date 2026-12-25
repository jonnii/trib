package engine

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"
)

// maxBehind is how long a check of a later stage gives way at most. After that it runs next
// to whatever else there is, or a busy queue would keep commits from ever passing the stage.
const maxBehind = 10 * time.Minute

// demand is how much there is to do that somebody waits for: work to land, and the first
// stage.
type demand struct {
	mu      sync.Mutex
	jobs    int
	changed chan struct{} // closed when that goes from none to some, or back
	behind  chan struct{} // taken by the one check that runs behind all that
}

func newDemand() *demand {
	return &demand{changed: make(chan struct{}), behind: make(chan struct{}, 1)}
}

// add counts a job until done is called.
func (d *demand) add() (done func()) {
	d.count(1)
	return func() { d.count(-1) }
}

func (d *demand) count(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	was := d.jobs > 0
	if d.jobs += n; was != (d.jobs > 0) {
		close(d.changed)
		d.changed = make(chan struct{})
	}
}

// now says whether there are any jobs, and returns a channel that is closed when that
// changes.
func (d *demand) now() (busy bool, changed <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.jobs > 0, d.changed
}

// behind runs the checks of a later stage. They would slow down landing if they ran next to
// it, and together they can need more memory than the machine has. So they run one at a
// time, whatever their stage and also when they look for what broke it, only while nothing
// else does, and start over if something came up.
type behind struct {
	Backend
	first *demand
	limit time.Duration
}

// behindOf returns a backend that gives way to this one. Other kinds than Local are shared,
// and hear which jobs that is about.
func behindOf(b Backend) Backend {
	l, ok := b.(*Local)
	if !ok {
		return yielding{b}
	}
	if l.first == nil {
		return apart(b)
	}
	return &behind{apart(l), l.first, maxBehind}
}

// inHurry returns a backend for hotfixes. With workers it gets the next one that has room.
// Otherwise it doesn't have to wait for other checks at all.
func inHurry(b Backend) Backend {
	if p, ok := b.(*Pool); ok {
		return urgent{p}
	}
	return apart(b)
}

type urgent struct{ *Pool }

func (u urgent) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	return u.runQueued(ctx, job, out, nil)
}

func (u urgent) runQueued(ctx context.Context, job Job, out io.Writer, queued chan<- struct{}) (Result, error) {
	job.Urgent = true
	return u.Pool.runQueued(ctx, job, out, queued)
}

type yielding struct{ Backend }

func (y yielding) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	job.Behind = true
	return y.Backend.Run(ctx, job, out)
}

// saysTurns says whether a backend uses Job.Turn.
func saysTurns(b Backend) bool {
	switch b := b.(type) {
	case yielding:
		return saysTurns(b.Backend)
	case *behind, *Pool, urgent:
		return true
	}
	return false
}

func (b *behind) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	start := time.Now()
	select {
	case b.first.behind <- struct{}{}:
		defer func() { <-b.first.behind }()
	case <-ctx.Done():
		return res, ctx.Err()
	}
	enough := time.NewTimer(b.limit)
	defer enough.Stop()
	patient := true
	turn := job.Turn
	if turn == nil {
		turn = func(bool) {}
	}
	for {
		busy, changed := b.first.now()
		for patient && busy {
			select {
			case <-changed:
			case <-enough.C:
				patient = false
			case <-ctx.Done():
				return res, ctx.Err()
			}
			busy, changed = b.first.now()
		}
		waited := time.Since(start)
		turn(true)
		var output bytes.Buffer
		run, stop := context.WithCancel(ctx)
		gaveWay, ended := make(chan bool, 1), make(chan struct{})
		go func() {
			if !patient {
				gaveWay <- false
				return
			}
			select {
			case <-changed:
				stop()
				gaveWay <- true
			case <-enough.C:
				patient = false
				gaveWay <- false
			case <-ended:
				gaveWay <- false
			}
		}()
		res, err = b.Backend.Run(run, job, &output)
		close(ended)
		interrupted := <-gaveWay && err != nil && ctx.Err() == nil
		stop()
		if interrupted {
			turn(false)
			continue
		}
		res.Queue += waited
		out.Write(output.Bytes())
		return res, err
	}
}
