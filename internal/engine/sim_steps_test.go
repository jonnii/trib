package engine

import (
	"context"
	"errors"
	"io"
	"regexp"
	"time"
)

var (
	simPromotion  = regexp.MustCompile(`TRIB_PROMOTION='([0-9a-f]+)'`)
	simStepCommit = regexp.MustCompile(`TRIB_COMMIT='([0-9a-f]+)'`)
)

// How a step went the last time that a promotion ran it.
const (
	stepBegan  = "began"
	stepNotYet = "not yet"
	stepDone   = "done"
	stepBad    = "failed"
)

// steps says whether the production of a simulation takes a step before its adapter.
func (w *world) steps() bool { return w.production && w.chance(50, "steps") }

// step runs what goes before a deployment. It has an effect, so it may only start again if it
// said that it isn't done yet.
func (b simBackend) step(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	found := simPromotion.FindStringSubmatch(job.Command)
	if found == nil {
		b.fail("a step doesn't hear which promotion it is for: %s", job.Command)
		return res, errors.New("no promotion")
	}
	id := found[1]
	b.mu.Lock()
	was := b.stepped[id]
	b.stepped[id] = stepBegan
	b.nth["step "+id]++
	n := b.nth["step "+id]
	b.mu.Unlock()
	if was != "" && was != stepNotYet {
		b.fail("the step for promotion %s ran again after it had %s", short(id), was)
	}
	b.count("steps")
	took := 5*time.Second + time.Duration(pick(b.seed, "step", id, n)%uint64(time.Minute))
	select {
	case <-ctx.Done():
		b.count("steps cut off")
		return res, ctx.Err()
	case <-time.After(took):
	}
	res.Run = took
	end := stepDone
	switch {
	case b.chance(30, "not yet", id, n):
		end, err = stepNotYet, &Untold{Checks: []string{string(job.Check)}, Said: "in review"}
		b.count("steps not done yet")
	case b.chance(5, "bad step", id, n):
		end = stepBad
		b.count("steps failed")
		io.WriteString(out, "no room\n")
	default:
		res.Passed = true
	}
	b.mu.Lock()
	b.stepped[id] = end
	if end == stepDone {
		b.stepped[simStepCommit.FindStringSubmatch(job.Command)[1]] = end
	}
	b.mu.Unlock()
	return res, err
}

// afterStep makes sure that a deployment comes after the step before it.
func (w *world) afterStep(commit string) {
	w.mu.Lock()
	end := w.stepped[commit]
	w.mu.Unlock()
	if w.steps() && end != stepDone {
		w.fail("the deployment of %s began before its step was done", short(commit))
	}
}
