package engine

import (
	"cmp"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

var (
	simPromotion  = regexp.MustCompile(`TRIB_PROMOTION='([0-9a-f]+)'`)
	simPackage    = regexp.MustCompile(`package_id='(made of [0-9a-f]+)'`)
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

// asksStep says whether a step tells what the production runs, by its package.
func (w *world) asksStep() bool { return w.steps() && w.chance(50, "asks a step") }

// step runs what goes before a deployment. It has an effect, so it may only start again if it
// said that it isn't done yet.
func (b simBackend) step(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	if job.Check == "package" {
		return b.makePackage(ctx, job)
	}
	if job.Check == "whats-live" {
		return b.whatsLive(ctx)
	}
	if !simPackage.MatchString(job.Command) {
		b.fail("a step doesn't get the package it needs: %s", job.Command)
	}
	found := simPromotion.FindStringSubmatch(job.Command)
	if found == nil {
		b.fail("a step doesn't hear which promotion it is for: %s", job.Command)
		return res, errors.New("no promotion")
	}
	id := found[1]
	b.mu.Lock()
	b.stepped["package "+simStepCommit.FindStringSubmatch(job.Command)[1]] = simPackage.FindStringSubmatch(job.Command)[1]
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

// makePackage is the step that others need. A trib watch that is replaced right after it can
// forget the answer, so there can be a few more than commits.
func (b simBackend) makePackage(ctx context.Context, job Job) (res Result, err error) {
	if strings.Contains(job.Command, "TRIB_STAGE") || strings.Contains(job.Command, "TRIB_PROMOTION") {
		b.fail("a package hears what it is for: %s", job.Command)
	}
	commit := simStepCommit.FindStringSubmatch(job.Command)[1]
	b.mu.Lock()
	b.nth["package "+commit]++
	again := b.nth["package "+commit] > 1
	b.mu.Unlock()
	b.count("packages")
	if again {
		b.count("packages made again")
	}
	select {
	case <-ctx.Done():
		return res, ctx.Err()
	case <-time.After(5*time.Second + time.Duration(pick(b.seed, "package", commit)%uint64(time.Minute))):
	}
	res.Passed, res.Given = true, map[string]string{"id": "made of " + commit}
	return res, nil
}

// whatsLive says which package the production has.
func (b simBackend) whatsLive(ctx context.Context) (res Result, err error) {
	select {
	case <-ctx.Done():
		return res, ctx.Err()
	case <-time.After(time.Second + time.Duration(pick(b.seed, "live", time.Now().UnixNano())%uint64(10*time.Second))):
	}
	if b.chance(b.net, "live", time.Now().UnixNano()) {
		b.count("steps that didn't say what runs")
		return res, nil
	}
	b.count("steps that said what runs")
	b.mu.Lock()
	defer b.mu.Unlock()
	runs := b.live.running() // which another commit with the same files may have been made for
	res.Passed, res.Given = true, map[string]string{"package_id": cmp.Or(b.stepped["package "+runs], "made of "+runs)}
	return res, nil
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
