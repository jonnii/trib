package engine

import (
	"context"
	"fmt"
	"time"
)

// JobNews is a line of what a worker says about a job. One without anything only means that
// it is still there.
type JobNews struct {
	Doubt  []byte        `json:"doubt,omitempty"` // it failed, and runs again from nothing
	Took   time.Duration `json:"took,omitempty"`
	Result *Result       `json:"result,omitempty"`
	Output []byte        `json:"output,omitempty"`
	Error  string        `json:"error,omitempty"` // it couldn't be run
	// Untold is there besides Error if the check said itself that it couldn't tell. An older
	// watcher takes that for a worker that couldn't run it, which comes to about the same.
	Untold *Untold `json:"untold,omitempty"`
	Leaves bool    `json:"leaves,omitempty"`
	// Closing says that the worker takes no more jobs. This one goes on.
	Closing bool `json:"closing,omitempty"`
	// Printed is what came out of the command since the last one of these.
	Printed []byte `json:"printed,omitempty"`
	// More ends this call. The rest comes in another one.
	More bool `json:"more,omitempty"`
}

// beginReport transfers the timeout from the assignment timer to the
// active call. A nil cancel means this attempt is already gone or reporting.
func (p *Pool) beginReport(id attemptID) (context.Context, context.CancelFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.running[id]
	if t == nil || !t.silent.Stop() {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(t.ctx)
	t.stop = cancel
	return ctx, cancel
}

// report accepts one line from the worker and says whether the call is over.
// Preemption can reassign the job between reading a line and acting on it.
func (p *Pool) report(id attemptID, news JobNews) (done bool) {
	p.mu.Lock()
	t := p.running[id]
	if t == nil {
		p.mu.Unlock()
		return true
	}
	t.worker.seen = time.Now()
	if news.Closing && !t.worker.closing {
		t.worker.closing = true
		p.tell()
	}
	t.job.Tape.Write(news.Printed)
	if news.Doubt != nil && t.job.Doubt != nil {
		p.mu.Unlock()
		t.job.Doubt(news.Doubt, news.Took)
		return false
	}
	defer p.mu.Unlock()
	switch {
	case news.More:
		t.stop = nil
		t.silent = time.AfterFunc(p.quiet, func() { p.lose(id, true, "it went quiet") })
	case news.Leaves:
		p.retry(t, false, "it is stopping")
	case news.Error != "":
		t.errs++
		if t.errs < mostErrors && !t.job.Step {
			p.retry(t, false, news.Error)
		} else {
			name := t.worker.Name
			p.free(t)
			err := fmt.Errorf("on worker %s: %s", name, news.Error)
			if news.Untold != nil {
				err = news.Untold
			}
			t.ended <- outcome{err: err}
		}
	case news.Result != nil:
		res := *news.Result
		res.worker, res.jobID, res.on = t.worker.Name, string(id), t.worker.On
		t.worker.finished(t, res.Passed)
		p.free(t)
		t.ended <- outcome{res: res, output: news.Output}
	default:
		return false
	}
	return true
}
