package engine

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jonnii/trib/internal/git"
)

// maxPending is how many can wait while the remote can't be reached.
const maxPending = 2000

// recorded counts the events of this process.
var recorded atomic.Int64

// recorder writes events down without holding up whatever they are about. A nil recorder
// does nothing.
type recorder struct {
	log     *eventLog
	sending sync.Mutex // so that they are written down in order
	mu      sync.Mutex
	pending []Event
	wake    chan struct{}
}

func newRecorder(repo Repo, branch string) *recorder {
	return &recorder{log: newEventLog(repo, branch), wake: make(chan struct{}, 1)}
}

// record notes that something happened. Events without a time happened now.
func (r *recorder) record(events ...Event) {
	if r == nil || len(events) == 0 {
		return
	}
	r.mu.Lock()
	r.pending = follow(r.pending, events)
	if extra := len(r.pending) - maxPending; extra > 0 {
		r.pending = slices.Delete(r.pending, 0, extra)
	}
	r.mu.Unlock()
	r.poke()
}

// follow puts events after others that weren't written down yet. What those said about a
// report no longer matters if it changed again.
func follow(pending, events []Event) []Event {
	for _, e := range events {
		if e.Time.IsZero() {
			e.Time = time.Now()
		}
		e.Time = e.Time.UTC().Truncate(time.Millisecond)
		if e.once == 0 {
			e.once = recorded.Add(1)
		}
		if e.about != "" {
			if i := slices.IndexFunc(pending, func(p Event) bool { return p.about == e.about }); i >= 0 {
				if pending[i].about, pending[i].now = "", nil; pending[i].Kind == Noted {
					pending = slices.Delete(pending, i, i+1)
				}
			}
		}
		pending = append(pending, e)
	}
	return pending
}

// changing says that some events are how a report got to be what it is now. There may be
// nothing else to say about it.
func changing(events []Event, about string, now []byte) []Event {
	if len(events) == 0 {
		events = []Event{{Kind: Noted}}
	}
	for i := range events {
		events[i].part = about
	}
	last := &events[len(events)-1]
	last.about, last.now = about, now
	return events
}

// flush writes down what is pending, and then some events that only happen if what is
// alongside gets there too.
func (r *recorder) flush(ctx context.Context, with git.Transaction, events ...Event) error {
	r.sending.Lock()
	defer r.sending.Unlock()
	r.mu.Lock()
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()
	err := r.log.add(ctx, follow(slices.Clone(pending), events), with)
	if err != nil {
		r.mu.Lock()
		r.pending = follow(pending, r.pending)
		r.mu.Unlock()
	}
	return err
}

// startRecording makes t write down what it does, until the returned function is called.
// Trouble with that is worth a mention, but never stops the work.
func (t *Trib) startRecording(ctx context.Context, branch string) (stop func()) {
	return t.startRecordingAs(ctx, branch, nil)
}

// startRecordingAs is that for a trib watch, which speaks for the reports.
func (t *Trib) startRecordingAs(ctx context.Context, branch string, w *Writer) (stop func()) {
	r := newRecorder(t.repo, branch)
	r.log.writer = w
	t.events = r
	quit, done := make(chan struct{}), make(chan struct{})
	complained := false
	send := func(ctx context.Context) bool {
		err := r.flush(ctx, nil)
		if err != nil && ctx.Err() == nil && !complained {
			fmt.Fprintf(t.out, "couldn't write down what happened: %v\n", err)
		}
		complained = err != nil
		t.page.tell()
		return err == nil
	}
	go func() {
		defer close(done)
		var sent time.Time
		wait := between
		look := time.NewTicker(5 * time.Second)
		defer look.Stop()
		for {
			select {
			case <-r.wake:
			case <-look.C:
				if !r.disturbed() {
					continue
				}
			case <-quit:
				return
			}
			select {
			case <-time.After(max(settle, wait-time.Since(sent))):
			case <-quit:
				return
			}
			if send(ctx) {
				wait = between
			} else {
				wait = min(wait*2, time.Minute)
				r.poke()
			}
			sent = time.Now()
		}
	}()
	return func() {
		close(quit)
		<-done
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		send(last)
	}
}

func (r *recorder) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}
