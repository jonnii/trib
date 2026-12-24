package engine

import (
	"context"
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
