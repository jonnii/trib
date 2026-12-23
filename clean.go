package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// CleanCheck is what came of running a stage's checks from nothing on a commit that
// had already passed. It catches passes that were only thanks to files kept from
// earlier runs, on this machine or on one that supplied evidence.
type CleanCheck struct {
	Commit string    `json:"commit"`
	Time   time.Time `json:"time"`
	Failed []string  `json:"failed,omitempty"` // until they pass from nothing on a newer commit
	Log    string    `json:"output,omitempty"` // the end of what those printed
}

// checkClean starts a clean check of a stage's newest verified commit in the
// background, if there hasn't been one for a while and there is something new to
// check. The tag stays where it is whatever the answer, but a check that fails has to
// run from nothing after that, whether or not a commit brings evidence for it.
func (t *Trib) checkClean(ctx context.Context, p *plan) {
	if t.clean || t.cleanEvery <= 0 || p.target == "" || p.pending > 0 || p.stage.Environment != "" {
		return
	}
	last := t.live.lastClean()
	if last.Commit == p.target || time.Since(last.Time) < t.cleanEvery || time.Since(t.cleanTried) < min(t.cleanEvery, maxRetry) {
		return
	}
	if !t.cleaning.CompareAndSwap(false, true) {
		return
	}
	t.cleanTried = time.Now()
	fmt.Fprintf(t.out, "%s: checking %s again from nothing\n", p.stage.Name, short(p.target))
	backend := apart(t.backend)
	t.searches.wg.Go(func() {
		defer t.cleaning.Store(false)
		result := CleanCheck{Commit: p.target}
		timing := Timing{Commit: p.target, By: "clean"}
		// One at a time, to leave room for whatever arrives in the meantime.
		for _, c := range p.checks {
			job := Job{Check: c.name, Command: c.command, Commit: p.target}
			var output bytes.Buffer
			res, err := backend.Run(ctx, job, &output)
			if err == nil && !res.Passed {
				var again Result // or it may just be flaky
				if again, err = backend.Run(ctx, job, io.Discard); again.Passed {
					fmt.Fprintf(t.out, "  %s: flaky, %s failed and then passed\n", c.name, short(p.target))
					res = again
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				fmt.Fprintf(t.out, "couldn't check %s from nothing: %s: %v\n", short(p.target), c.name, err)
				return
			}
			state := "passed"
			if !res.Passed {
				state = "failed"
				result.Failed = append(result.Failed, c.name)
				result.Log += fmt.Sprintf("%s:\n%s\n", c.name, output.Bytes())
			}
			timing.Checks = append(timing.Checks, CheckTime{c.name, state, res.Run.Seconds()})
		}
		result.Time, timing.Time = time.Now(), time.Now()
		result.Log = tail(result.Log)
		t.live.cleaned(result, timing)
		fmt.Fprintf(t.out, "%s\n%s", result, result.Log)
	})
}

func (c CleanCheck) String() string {
	if len(c.Failed) > 0 {
		return fmt.Sprintf("%s passed at %s, but not when run from nothing", strings.Join(c.Failed, ", "), short(c.Commit))
	}
	return fmt.Sprintf("%s also passed from nothing", short(c.Commit))
}

func (r *reporter) lastClean() CleanCheck {
	if r == nil {
		return CleanCheck{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.report.Clean == nil {
		return CleanCheck{}
	}
	return *r.report.Clean
}

func (r *reporter) cleaned(c CleanCheck, timing Timing) {
	r.update(func(rep *Report) {
		rep.Clean = &c
		rep.Timings = newest(append([]Timing{timing}, rep.Timings...))
	})
}

// distrusts says whether a check failed when it last ran from nothing, though it had
// passed.
func (r *reporter) distrusts(check string) bool {
	return slices.Contains(r.lastClean().Failed, check)
}

// trust takes that back, now that the check has passed from nothing.
func (r *reporter) trust(check string) {
	r.update(func(rep *Report) {
		c := *rep.Clean
		c.Failed = slices.DeleteFunc(slices.Clone(c.Failed), func(name string) bool { return name == check })
		if len(c.Failed) == 0 {
			c.Log = ""
		}
		rep.Clean = &c
	})
}
