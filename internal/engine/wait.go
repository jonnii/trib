package engine

import (
	"context"
	"fmt"
	"io"
	"time"
)

// WaitOptions controls polling after submission. A zero timeout waits until
// the caller cancels or the watcher answers.
type WaitOptions struct {
	NoWait   bool
	Timeout  time.Duration
	Interval time.Duration
}

func (w WaitOptions) context(ctx context.Context) (context.Context, context.CancelFunc) {
	if w.Timeout > 0 {
		return context.WithTimeout(ctx, w.Timeout)
	}
	return context.WithCancel(ctx)
}

func pause(ctx context.Context, d time.Duration) {
	if d > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
}

// pollProgress prints each change once, even when many polls give the same answer.
type pollProgress struct {
	out  io.Writer
	last string
}

func (p *pollProgress) say(line string) {
	if line != p.last {
		fmt.Fprintln(p.out, line)
		p.last = line
	}
}
