package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

// When a commit is pushed to the base of a stack, GitHub only marks the lowest pull request as
// merged. The others stay open, and as their commits are on the base by then, nothing can
// change that any more. GitHub also refuses to change the base of a pull request in a stack. So
// before a stack lands, it is dissolved and each pull request goes into the target. Then GitHub
// marks all of them as merged. (Tried on 2026-12-24, the documentation doesn't say.)

// inStack is what the plan keeps if GitHub has the pull requests in a stack.
const inStack = "stack"

func prepare(ctx context.Context, req adapter.PrepareRequest) (adapter.StackPlan, error) {
	if req.Number != 0 {
		return adapter.StackPlan{}, errors.New("this lands the pull requests of a stack themselves, so there is no combined one to go on with. Run trib land --stack where it was handed over")
	}
	repo, err := github.OpenAs(ctx, req.Remote)
	if err != nil {
		return adapter.StackPlan{}, err
	}
	if req.Plan == nil {
		return plan(ctx, repo, req.Target, req.Branch)
	}
	if err := flatten(ctx, repo, req.Target, *req.Plan); err != nil {
		// Whoever asked is told that nothing is ready, so nothing should have changed.
		return *req.Plan, errors.Join(err, restore(ctx, repo, *req.Plan))
	}
	return *req.Plan, nil
}

// plan follows the bases of the pull requests from the top of a stack down to the target.
func plan(ctx context.Context, repo github.Repo, target, top string) (p adapter.StackPlan, err error) {
	open, err := repo.OpenPulls(ctx)
	if err != nil {
		return p, err
	}
	of := func(branch string) *github.Pull {
		var found *github.Pull
		for _, o := range github.Of(open, branch) {
			if found == nil || found.Stack == nil && o.Stack != nil {
				found = &o
			}
		}
		return found
	}
	for _, o := range open {
		if o.Base.Ref == top {
			return p, fmt.Errorf("#%d is on top of %s and would be left behind. Run this from the top of the stack, or land the branches one by one", o.Number, top)
		}
	}
	seen := map[string]bool{}
	for branch := top; branch != target; {
		if seen[branch] {
			return p, fmt.Errorf("the pull requests go in circles at %s", branch)
		}
		seen[branch] = true
		pull := of(branch)
		if pull == nil {
			if branch == top {
				return p, fmt.Errorf("%s has no open pull request", branch)
			}
			closed, err := repo.ClosedPulls(ctx)
			if err != nil {
				return p, err
			}
			if !slices.ContainsFunc(github.Of(closed, branch), func(c github.Pull) bool { return !c.Merged.IsZero() }) {
				return p, fmt.Errorf("%s is below this and has no open pull request", branch)
			}
			break // it landed before, so the stack starts above it
		}
		if pull.Stack != nil {
			p.Keep = inStack
		}
		p.Members = append(p.Members, adapter.StackMember{Branch: branch, Commit: pull.Head.SHA, Into: pull.Base.Ref, Number: pull.Number, URL: pull.HTMLURL})
		branch = pull.Base.Ref
	}
	slices.Reverse(p.Members)
	return p, nil
}

// flatten has each pull request go into the target. It leaves alone what is done already.
func flatten(ctx context.Context, repo github.Repo, target string, p adapter.StackPlan) error {
	for _, m := range p.Members {
		now, err := get(ctx, repo, m.Number)
		if err != nil {
			return err
		}
		if now.Head.SHA != m.Commit {
			return fmt.Errorf("#%d has other commits now", m.Number)
		}
		if now.State != "open" {
			return fmt.Errorf("#%d isn't open any more", m.Number)
		}
		if now.Base.Ref == target {
			continue
		}
		if now.Stack != nil {
			if err := repo.Send(ctx, http.MethodPost, fmt.Sprintf("/stacks/%d/unstack", now.Stack.Number), nil, nil); err != nil {
				return fmt.Errorf("dissolving the stack: %w", err)
			}
		}
		if err := setBase(ctx, repo, m.Number, target); err != nil {
			return err
		}
	}
	return nil
}

// restore puts the bases back, and makes a stack again if there was one.
func restore(ctx context.Context, repo github.Repo, p adapter.StackPlan) error {
	stacked, open := true, true
	var numbers []int
	for _, m := range p.Members {
		now, err := get(ctx, repo, m.Number)
		if err != nil {
			return err
		}
		numbers = append(numbers, m.Number)
		stacked = stacked && now.Stack != nil
		if now.State != "open" {
			open = false
			continue
		}
		if now.Base.Ref != m.Into {
			if err := setBase(ctx, repo, m.Number, m.Into); err != nil {
				return err
			}
		}
	}
	if p.Keep != inStack || stacked || !open || len(numbers) < 2 {
		return nil
	}
	if err := repo.Send(ctx, http.MethodPost, "/stacks", map[string]any{"pull_requests": numbers}, nil); err != nil {
		return fmt.Errorf("making the stack again: %w", err)
	}
	return nil
}

type pull struct {
	github.Pull
	State string
}

func get(ctx context.Context, repo github.Repo, number int) (p pull, err error) {
	return p, repo.Get(ctx, fmt.Sprintf("/pulls/%d", number), &p)
}

func setBase(ctx context.Context, repo github.Repo, number int, base string) error {
	if err := repo.Send(ctx, http.MethodPatch, fmt.Sprintf("/pulls/%d", number), map[string]any{"base": base}, nil); err != nil {
		return fmt.Errorf("changing the base of #%d to %s: %w", number, base, err)
	}
	return nil
}

// mergedWithin is how long GitHub gets to notice that pull requests are merged.
var mergedWithin = 20 * time.Second

func finish(ctx context.Context, req adapter.FinishRequest) (a adapter.FinishAnswer, err error) {
	repo, err := github.OpenAs(ctx, req.Remote)
	if err != nil {
		return a, err
	}
	return finishWith(ctx, repo, req)
}

func finishWith(ctx context.Context, repo github.Repo, req adapter.FinishRequest) (a adapter.FinishAnswer, err error) {
	if !req.Landed {
		return adapter.FinishAnswer{Done: true}, restore(ctx, repo, req.Plan)
	}
	for until := time.Now().Add(mergedWithin); ; {
		a = adapter.FinishAnswer{Done: true}
		for _, m := range req.Plan.Members {
			now, err := get(ctx, repo, m.Number)
			if err != nil {
				return a, err
			}
			if now.State == "open" {
				a.Why = fmt.Sprintf("GitHub doesn't show #%d as merged yet", m.Number)
				break
			}
		}
		if a.Why == "" || time.Now().After(until) {
			return a, nil
		}
		select {
		case <-ctx.Done():
			return a, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
