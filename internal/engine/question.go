package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
)

const (
	// questionLimit is how long a step gets, if it doesn't say, that only answers something.
	questionLimit = 5 * time.Minute
)

// askEvery is how long trib goes by what a step last said that an environment runs, unless it
// has a reason to look again. Such a step takes a worker each time. Tests set it.
var askEvery = time.Minute

// environments remembers what steps said that environments run. Everybody in a trib watch
// shares it, so that one who just asked saves the others from doing so.
type environments struct {
	mu sync.Mutex
	by map[string]*environmentAnswer // by stage
	wg sync.WaitGroup
}

type environmentAnswer struct {
	began  time.Time
	done   chan struct{} // closed once there is an answer
	commit string
	err    error
}

func (a *environmentAnswer) ended() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// running asks a stage's environment which commit it runs. An answer from a step counts if it
// was asked since then.
func (t *Trib) running(ctx context.Context, ref string, stage Stage, since time.Time) (string, error) {
	for {
		a, err := t.askRunning(ctx, ref, stage, since)
		if err != nil {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-a.done:
		}
		// It may have begun before that, for somebody who didn't mind.
		if !a.began.Before(since) {
			return a.commit, a.err
		}
	}
}

// askRunning returns the latest answer, which may not be there yet, and asks if that is too old.
func (t *Trib) askRunning(ctx context.Context, ref string, stage Stage, since time.Time) (*environmentAnswer, error) {
	if !stage.AsksStep() {
		a := &environmentAnswer{began: time.Now(), done: make(chan struct{})}
		a.commit, a.err = runningAt(ctx, stage)
		close(a.done)
		return a, nil
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	es := t.environments
	es.mu.Lock()
	defer es.mu.Unlock()
	if a := es.by[stage.Name]; a != nil && (!a.ended() || !a.began.Before(since)) {
		return a, nil
	}
	a := &environmentAnswer{began: time.Now(), done: make(chan struct{})}
	es.by[stage.Name] = a
	es.wg.Go(func() {
		defer close(a.done)
		if a.commit, a.err = t.runningByStep(ctx, config, head, stage); a.err != nil {
			a.err = fmt.Errorf("asking what %s is running: %s: %w", stage.Name, stage.Environment, a.err)
		}
	})
	return a, nil
}

// lately is running for somebody who comes by now and then and can't wait. It returns the last
// answer that was asked for after a time, or nil if there is none yet, and asks again until an
// environment runs a commit.
func (t *Trib) lately(ctx context.Context, ref string, stage Stage, after time.Time, commit string) (*environmentAnswer, error) {
	t.environments.mu.Lock()
	last := t.environments.by[stage.Name]
	t.environments.mu.Unlock()
	if last != nil && (!last.ended() || last.began.Before(after)) {
		last = nil
	}
	if last != nil && last.commit == commit {
		return last, nil
	}
	since := after
	if last != nil {
		since = time.Now().Add(-notYetWait)
	}
	next, err := t.askRunning(ctx, ref, stage, since)
	if err != nil {
		return nil, err
	}
	if next.ended() && !next.began.Before(after) {
		return next, nil
	}
	return last, nil
}

func (t *Trib) runningByStep(ctx context.Context, config *Config, head string, stage Stage) (string, error) {
	given, _, err := t.askStep(ctx, stage.Environment, config.Steps[stage.Environment], head, []string{"TRIB_STAGE=" + stage.Name})
	if err != nil {
		return "", err
	}
	commit, ok := given["commit"]
	if !ok {
		return t.commitWith(stage, given)
	}
	if !commitID.MatchString(commit) {
		return "", fmt.Errorf("it gives %q as the commit, which isn't a full hash", oneLine(commit, 80))
	}
	return commit, nil
}

// commitWith finds the commit that went to a stage with a package that runs there. Several can
// share one, and then it is the last of them.
func (t *Trib) commitWith(stage Stage, given map[string]string) (string, error) {
	rep, err := t.repo.promotions(stage.Name)
	if err != nil {
		return "", err
	}
	var tried string
	for _, p := range rep.Past {
		if p.Rollout == nil || p.Ended == nil && p.Rollout.Done < len(p.Rollout.Parts) {
			continue // it can't be there yet
		}
		has := true
		for name, value := range given {
			has = has && p.Rollout.Given[name] == value
		}
		switch {
		case !has:
		case p.State != PromotionStateFailed:
			return p.Commit, nil
		case tried == "":
			tried = p.Commit // it may have got there after all
		}
	}
	if tried != "" {
		return tried, nil
	}
	var says []string
	for _, name := range slices.Sorted(maps.Keys(given)) {
		says = append(says, strings.ReplaceAll(name, "_", " ")+" "+given[name])
	}
	return "", fmt.Errorf("%s runs %s, and trib didn't put that there", stage.Name, strings.Join(says, ", "))
}

// askStep runs a step that only answers a question, so it may be asked again at any time. said
// is what it printed last.
func (t *Trib) askStep(ctx context.Context, name string, step cfg.Step, commit string, vars []string) (given map[string]string, said string, err error) {
	limit := cmp.Or(step.Limit, questionLimit)
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var mu sync.Mutex
	var waits string
	given, output, err := t.tryStep(limited, name, step, commit, vars, nil, true, func(why string) {
		mu.Lock()
		defer mu.Unlock()
		waits = why
	})
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		mu.Lock()
		defer mu.Unlock()
		err = fmt.Errorf("it didn't answer within %s", limit)
		if waits != "" {
			err = fmt.Errorf("%w: %s", err, waits)
		}
	}
	return given, output.said.String(), err
}

// decide has a step answer about a promotion: it agrees by ending well, and has to be asked
// again if it isn't done yet.
func (p *promoter) decide(ctx context.Context, job hookJob) (hook PromotionHook) {
	hook = job.hook
	about := job.call.request
	_, said, err := p.askStep(ctx, hook.Name, job.config.Steps[hook.Name], job.head,
		[]string{"TRIB_COMMIT=" + about.Commit, "TRIB_STAGE=" + about.Stage, "TRIB_FROM=" + about.From})
	hook.Reason = said
	failed, bad := errors.AsType[*stepFailed](err)
	switch late := untold(err); {
	case err == nil:
		hook.State = "passed"
	case late != nil:
		hook.State, hook.Reason = "pending", late.Said
	case bad:
		hook.State, hook.Reason = "failed", failed.said
	default:
		hook.State, hook.Reason = "unanswered", oneLine(err.Error(), 300)
	}
	return hook
}
