package engine

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// Stagger the first rounds of observation, hotfixes and promotions so they
// take turns with the rest of Watch. Wake signals shorten later waits.
type pollLoop struct {
	stagger, every time.Duration
	wake           <-chan struct{}
	problem        string
}

// start polls until cancellation and returns a function that waits for it.
// A successful round with more work can go again immediately.
func (p pollLoop) start(ctx context.Context, out io.Writer, round func(woken bool) (more bool, err error)) func() {
	var wg sync.WaitGroup
	wg.Go(func() {
		timer := time.NewTimer(p.stagger)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		var last string
		var woken bool
		for ctx.Err() == nil {
			more, err := round(woken)
			problem := ""
			if err != nil {
				problem = err.Error()
			}
			if problem != "" && problem != last && ctx.Err() == nil {
				fmt.Fprintf(out, "%s: %s\n", p.problem, problem)
			}
			last = problem
			if more && err == nil {
				timer.Reset(0)
			} else {
				timer.Reset(p.every)
			}
			select {
			case <-ctx.Done():
				return
			case <-p.wake:
				woken = true
			case <-timer.C:
				woken = false
			}
		}
	})
	return wg.Wait
}
