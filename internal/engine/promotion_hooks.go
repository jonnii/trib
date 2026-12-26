package engine

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/config"
)

// A hook answers about one change to one environment under one version of
// trib.yaml. Advancing the branch alone does not invalidate a decision.
type PromotionReview struct {
	Commit string          `json:"commit"`
	From   string          `json:"from"`
	Config string          `json:"config"`
	Hooks  []PromotionHook `json:"hooks"`
}

// PromotionHook keeps the verdict separate from what the project does with it.
type PromotionHook struct {
	Name     string    `json:"name"`
	Advisory bool      `json:"advisory,omitempty"`
	State    string    `json:"state"` // checking, passed, failed, pending or unanswered
	Reason   string    `json:"reason,omitempty"`
	Checked  time.Time `json:"checked"`
}

func (h PromotionHook) String() string {
	name := h.Name
	if h.Advisory {
		name += " (advisory)"
	}
	s := name + " " + h.State
	if h.Reason != "" {
		s += " — " + h.Reason
	}
	return s
}

// block returns a reason and whether the watcher is still obtaining a first
// answer. Only an explicit pass from every required hook permits deployment.
func (review PromotionReview) block(stage Stage) (string, bool) {
	if stage.Promotion == nil {
		return "", false
	}
	var waiting []string
	for _, name := range stage.Promotion.Required {
		i := slices.IndexFunc(review.Hooks, func(h PromotionHook) bool { return h.Name == name && !h.Advisory })
		if i < 0 || review.Hooks[i].State == "checking" {
			waiting = append(waiting, name)
		} else if h := review.Hooks[i]; h.State != "passed" {
			return h.String(), false
		}
	}
	if len(waiting) > 0 {
		return "waiting for " + strings.Join(waiting, ", "), true
	}
	return "", false
}

func (r Repo) promotionConfig(head string) (string, error) {
	return r.git("rev-parse", "--verify", head+":"+config.File)
}

func (rep PromotionReport) review(policy, from, commit string) PromotionReview {
	for _, review := range rep.Reviews {
		if review.Config == policy && review.From == from && review.Commit == commit {
			return review
		}
	}
	return PromotionReview{}
}

func (r Repo) reviewPromotion(head string, rep PromotionReport, from, commit string) (PromotionReview, error) {
	policy, err := r.promotionConfig(head)
	if err != nil {
		return PromotionReview{}, err
	}
	return rep.review(policy, from, commit), nil
}

// Only the promoter writes the report. Individual programs run apart from
// that loop so that a slow hook cannot stall deployments to other stages.
type promotionHooks struct {
	running map[hookCall]<-chan PromotionHook
	wg      sync.WaitGroup
}

type hookCall struct {
	request adapter.PromotionRequest
	name    string
}

const (
	reviewLimit = 50
	hookRetry   = 30 * time.Second
)

func (p *promoter) runHook(ctx context.Context, job hookJob) {
	call, hook := job.call, job.hook
	if p.hooks.running == nil {
		p.hooks.running = make(map[hookCall]<-chan PromotionHook)
	}
	done := make(chan PromotionHook, 1)
	p.hooks.running[call] = done
	p.hooks.wg.Go(func() {
		if job.config.IsStep(hook.Name) {
			hook = p.decide(ctx, job)
			hook.Checked = time.Now().UTC()
			done <- hook
			return
		}
		var a adapter.PromotionAnswer
		err := p.repo.askAdapter(ctx, "trib-hook-"+hook.Name, call.request, &a)
		hook.Checked = time.Now().UTC()
		hook.Reason = oneLine(a.Reason, 300)
		switch {
		case err != nil:
			// An adapter's stderr may contain credentials. Keep it out of Git.
			hook.State, hook.Reason = "unanswered", "no valid answer"
			if ctx.Err() == nil {
				fmt.Fprintf(p.out, "%s: promotion hook %s: %v\n", call.request.Stage, hook.Name, err)
			}
		case a.Pending:
			hook.State = "pending"
		case *a.Passed:
			hook.State = "passed"
		default:
			hook.State = "failed"
		}
		done <- hook
	})
}

// collect returns only completed calls. An obsolete result cannot satisfy
// another request, and discarding a result on a failed write just retries it.
func (h *promotionHooks) collect() map[hookCall]PromotionHook {
	var results map[hookCall]PromotionHook
	for call, done := range h.running {
		select {
		case result := <-done:
			if results == nil {
				results = make(map[hookCall]PromotionHook)
			}
			results[call] = result
			delete(h.running, call)
		default:
		}
	}
	return results
}

type hookJob struct {
	call hookCall
	hook PromotionHook
	// The branch decides who has a say, and not the commit that wants to go somewhere.
	config *Config
	head   string
}

type hookRound struct {
	results map[hookCall]PromotionHook
	jobs    []hookJob
}

// Give every destination a first answer before polling the same hooks again.
// Otherwise four slow approval services can starve a later stage indefinitely.
func (p *promoter) startHooks(ctx context.Context, jobs []hookJob) {
	slices.SortStableFunc(jobs, func(a, b hookJob) int {
		if a.hook.Checked.IsZero() && b.hook.Checked.IsZero() && a.hook.Advisory != b.hook.Advisory {
			if a.hook.Advisory {
				return 1
			}
			return -1
		}
		return a.hook.Checked.Compare(b.hook.Checked)
	})
	for _, job := range jobs {
		if len(p.hooks.running) >= hooksAtOnce {
			break
		}
		p.runHook(ctx, job)
	}
}

func (p *promoter) reviewStage(ctx context.Context, c *Config, head string, stage Stage, round *hookRound) error {
	rep, err := p.repo.promotions(stage.Name)
	if err != nil {
		return err
	}
	policy, err := p.repo.promotionConfig(head)
	if err != nil {
		return err
	}
	_, from, err := p.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return err
	}
	before, _ := c.Before(stage)
	_, latest, err := p.repo.tag(before.Tag())
	if err != nil {
		return err
	}
	tip, err := p.repo.hotfixTip(stage.Name)
	if err != nil {
		return err
	}
	was := len(rep.Reviews)
	rep.Reviews = slices.DeleteFunc(rep.Reviews, func(r PromotionReview) bool {
		return r.From != from || r.Config != policy
	})
	changed := len(rep.Reviews) != was
	// A rollback or another older verified version can be requested explicitly.
	var requested string
	if id, a, err := p.asked(stage.Name); err != nil {
		return err
	} else if id != "" && rep.answer(id).ID == "" && a.From == from {
		if why, err := p.refuse(c, head, stage, a); err != nil {
			return err
		} else if why == "" {
			requested = a.Commit
		}
	}
	for _, commit := range []string{latest, tip, requested} {
		if commit == "" || commit == from && commit != requested || rep.review(policy, from, commit).Commit != "" {
			continue
		}
		if commit != requested {
			d, err := p.checkPromotion(head, stage.Name, from, commit, stagePasses{stage: before.Name, latest: latest})
			if err != nil {
				return err
			}
			if d.refused != "" {
				continue
			}
		}
		r := PromotionReview{From: from, Commit: commit, Config: policy}
		for _, name := range stage.Promotion.Required {
			r.Hooks = append(r.Hooks, PromotionHook{Name: name, State: "checking"})
		}
		for _, name := range stage.Promotion.Advisory {
			r.Hooks = append(r.Hooks, PromotionHook{Name: name, State: "checking", Advisory: true})
		}
		rep.Reviews = append([]PromotionReview{r}, rep.Reviews...)
		changed = true
	}
	rep.Reviews = rep.Reviews[:min(reviewLimit, len(rep.Reviews))]
	for _, review := range rep.Reviews {
		req := adapter.PromotionRequest{Version: adapter.Version, Event: "promotion", Repo: path.Base(p.repo.Dir),
			Branch: p.branch, Stage: stage.Name, From: from, Commit: review.Commit, Config: policy}
		for i, hook := range review.Hooks {
			call := hookCall{req, hook.Name}
			if result, ok := round.results[call]; ok {
				review.Hooks[i] = result
				changed = true
				continue
			}
			if hook.State == "passed" || hook.State == "failed" || time.Since(hook.Checked) < hookRetry {
				continue
			}
			if p.hooks.running[call] == nil {
				round.jobs = append(round.jobs, hookJob{call, hook, c, head})
			}
		}
	}
	if changed {
		return p.report(ctx, stage, rep)
	}
	return nil
}
