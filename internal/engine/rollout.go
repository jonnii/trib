package engine

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
)

const (
	// stepLimit is how long a step gets if it doesn't say, with all the times that it said
	// that it isn't done yet.
	stepLimit = 30 * time.Minute
)

// notYetWait is how long trib leaves such a step alone, and later up to notYetMost. Tests set it.
var notYetWait, notYetMost = 15 * time.Second, 5 * time.Minute

// Rollout is how far a promotion is that takes several things, or a step.
type Rollout struct {
	Parts []string `json:"parts"` // steps and adapters, in order
	Done  int      `json:"done"`  // how many of them are
	// Running is a step from just before it starts until trib knows how it ended.
	Running string     `json:"running,omitempty"`
	Began   *time.Time `json:"began,omitempty"` // when the next part, or the last wait, did
	Tries   int        `json:"tries,omitempty"` // how often it said that it isn't done yet
}

// runningSteps has what each stage's promotions run in this process.
type runningSteps struct {
	by map[string]*runningStep
	wg sync.WaitGroup
}

type runningStep struct {
	promotion, commit, name string

	mu    sync.Mutex
	usual string // what to say about it while it runs
	waits string // or what it waits for
	ended *time.Time
	err   error
}

func (s *runningStep) say(waits string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waits = waits
}

func (s *runningStep) end(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := time.Now().UTC()
	s.err, s.ended = err, &at
}

func (s *runningStep) state() (why string, ended *time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cmp.Or(s.waits, s.usual), s.ended, s.err
}

// rolloutPlan returns what deploys a commit, and the config that has its steps. That is the
// commit's own, so that what puts it in production is what put it in staging.
func (p *promoter) rolloutPlan(config *Config, stage Stage, commit string) (*Config, []string, error) {
	own, err := p.repo.config(commit)
	if err != nil {
		return nil, nil, err
	}
	if then, err := own.Stage(stage.Name); err == nil && then.Deploys() {
		return own, then.Deploy, nil
	}
	return config, stage.Deploy, nil
}

// rollOut takes a promotion on until it has to wait. Before a step starts, it writes that down
// where the next trib watch finds it, since a step has an effect and can't just run again.
func (p *promoter) rollOut(ctx context.Context, config *Config, stage Stage, rep PromotionReport, now Promotion) error {
	plan, parts, err := p.rolloutPlan(config, stage, now.Commit)
	if err != nil {
		return err
	}
	r := Rollout{Parts: parts}
	if now.Rollout != nil {
		r = *now.Rollout
	}
	now.Rollout = &r
	at := time.Now().UTC()
	last := p.steps.by[stage.Name]
	switch {
	case last != nil && last.promotion != now.ID:
		if _, ended, _ := last.state(); ended == nil {
			// Two at once could undo each other's work, and stopping one leaves it half done.
			now.Why = fmt.Sprintf("waits until %s has ended, which still runs for %s", last.name, short(last.commit))
			return p.keep(ctx, stage, rep, now)
		}
		delete(p.steps.by, stage.Name)
	case last != nil && r.Running != "":
		why, ended, err := last.state()
		if ended == nil {
			now.Why = why
			return p.keep(ctx, stage, rep, now)
		}
		if ctx.Err() != nil {
			return nil // it was cut off, and the next trib watch says so
		}
		r.Running = ""
		switch late := untold(err); {
		case err == nil:
			r.next()
			now.Why = ""
		case late != nil:
			r.Tries++
			now.Why = last.name + " isn't done yet"
			if late.Said != "" {
				now.Why += ": " + late.Said
			}
		default:
			now.end(PromotionStateFailed, last.name+": "+err.Error(), at)
		}
	case r.Running != "":
		now.end(PromotionStateFailed, fmt.Sprintf("trib watch was replaced while %s ran, so nobody can tell how that ended; look there before you promote again", r.Running), at)
	}
	for now.Ended == nil {
		if r.Began == nil {
			r.Began = &at
		}
		if r.Done >= len(r.Parts) {
			p.confirm(ctx, stage, &now)
			break
		}
		name := r.Parts[r.Done]
		if !plan.IsStep(name) {
			if p.deployPart(ctx, name, stage, &now) {
				continue
			}
			break
		}
		limit := cmp.Or(plan.Steps[name].Limit, stepLimit)
		left := limit - time.Since(*r.Began)
		if left <= 0 {
			now.end(PromotionStateFailed, fmt.Sprintf("%s took more than %s: %s", name, limit, now.Why), at)
			break
		}
		if r.Tries > 0 && last != nil && last.name == name {
			_, ended, _ := last.state()
			if time.Since(*ended) < min(max(time.Since(*r.Began)/10, notYetWait), notYetMost) {
				break
			}
		}
		r.Running, now.Started = name, true
		if r.Tries == 0 {
			now.Why = name + " is running"
		}
		if err := p.keep(ctx, stage, rep, now); err != nil {
			return err
		}
		p.startStep(ctx, plan, stage, now, name, left)
		return nil
	}
	if ctx.Err() != nil {
		return nil
	}
	return p.keep(ctx, stage, rep, now)
}

func (r *Rollout) next() { r.Done, r.Began, r.Tries = r.Done+1, nil, 0 }

func (p *promoter) startStep(ctx context.Context, plan *Config, stage Stage, now Promotion, name string, left time.Duration) {
	s := &runningStep{promotion: now.ID, commit: now.Commit, name: name, usual: now.Why}
	if p.steps.by == nil {
		p.steps.by = map[string]*runningStep{}
	}
	p.steps.by[stage.Name] = s
	vars := []string{"TRIB_COMMIT=" + now.Commit, "TRIB_STAGE=" + stage.Name, "TRIB_FROM=" + now.From, "TRIB_PROMOTION=" + now.ID}
	step := plan.Steps[name]
	p.steps.wg.Go(func() {
		limited, cancel := context.WithTimeoutCause(ctx, left, fmt.Errorf("it took more than %s, so trib stopped it", cmp.Or(step.Limit, stepLimit)))
		defer cancel()
		err := p.runStep(limited, name, step, now.Commit, vars, s.say)
		if err != nil && limited.Err() != nil {
			err = context.Cause(limited)
		}
		s.end(err)
	})
}

// deployPart asks an adapter that is one of several parts, and says whether it is done.
func (p *promoter) deployPart(ctx context.Context, name string, stage Stage, now *Promotion) (done bool) {
	r := now.Rollout
	var answer adapter.DeployAnswer
	err := p.repo.askAdapter(ctx, "trib-deploy-"+name, adapter.DeployRequest{Version: adapter.Version, Ask: "deploy",
		Stage: stage.Name, Commit: now.Commit, Since: *r.Began}, &answer)
	if ctx.Err() != nil {
		return false
	}
	at := time.Now().UTC()
	waited := at.Sub(*r.Began)
	switch {
	case err != nil:
		now.Why = name + ": " + err.Error()
		if r.Tries == 0 && waited > silentLimit {
			now.end(PromotionStateFailed, now.Why, at)
		}
	case answer.State == adapter.Failed:
		now.end(PromotionStateFailed, name+": "+cmp.Or(answer.Why, "it failed"), at)
	case answer.State == adapter.Deployed:
		now.Started, now.Why, now.URL = true, "", cmp.Or(answer.URL, now.URL)
		r.next()
		return true
	default:
		now.Started, now.Why, now.URL, r.Tries = true, name+" is deploying", answer.URL, 1
		if answer.Why != "" {
			now.Why = name + ": " + answer.Why
		}
	}
	if now.Ended == nil && waited > deployLimit {
		now.end(PromotionStateFailed, fmt.Sprintf("it took more than %s: %s", deployLimit, now.Why), at)
	}
	return false
}

// confirm ends a rollout whose parts are done once the environment says that it runs the commit.
func (p *promoter) confirm(ctx context.Context, stage Stage, now *Promotion) {
	runs, err := running(ctx, stage)
	at := time.Now().UTC()
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		now.Why = err.Error()
	case runs != now.Commit:
		now.Why = fmt.Sprintf("everything ran, but the environment says that it runs %s", short(runs))
	default:
		now.end(PromotionStateDone, "", at)
		return
	}
	if at.Sub(*now.Rollout.Began) > deployLimit {
		now.end(PromotionStateFailed, fmt.Sprintf("it took more than %s: %s", deployLimit, now.Why), at)
	}
}

// keep writes down where a promotion is, if that is news.
func (p *promoter) keep(ctx context.Context, stage Stage, rep PromotionReport, now Promotion) error {
	i := slices.IndexFunc(rep.Past, func(o Promotion) bool { return o.ID == now.ID })
	was := rep.Past[i]
	if reflect.DeepEqual(was, now) {
		return nil
	}
	if was.State != now.State || was.Why != now.Why {
		fmt.Fprintf(p.out, "%s: %s\n", stage.Name, now)
	}
	rep.Past[i] = now
	return p.report(ctx, stage, rep)
}
