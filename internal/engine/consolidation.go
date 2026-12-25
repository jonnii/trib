package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

// combinedStacks is what a worker says that can land one pull request with a whole stack.
const combinedStacks = "combined-stacks"

// checkCombined makes sure that a pull request with a whole stack in it is only that: a clean
// merge of the top member into a commit of the target, where each member has the work of the
// one below. What the request says about it is only a claim.
func (r Repo) checkCombined(plan *adapter.StackPlan, target, head string) error {
	c := plan.Combined
	if c == nil {
		return errors.New("the request doesn't name the combined pull request")
	}
	if c.Into != target || plan.Members[0].Into != target {
		return errors.New("the stack isn't for " + target)
	}
	parents, err := r.git("--no-replace-objects", "show", "-s", "--format=%P %T", c.Commit)
	if err != nil {
		return err
	}
	base, _, _ := strings.Cut(parents, " ")
	if !isID(base) {
		return errors.New("the combined commit has no parents")
	}
	if _, err := r.git("--no-replace-objects", "merge-base", "--is-ancestor", base, head); err != nil {
		return errors.New("the combined commit isn't based on " + target)
	}
	seen, numbers := map[string]bool{c.Branch: true, target: true}, map[int]bool{c.Number: true}
	prev := base
	for i, m := range plan.Members {
		if seen[m.Branch] || numbers[m.Number] || m.Commit == prev {
			return fmt.Errorf("%s doesn't add anything to the stack, or is in it twice", m.Branch)
		}
		if i > 0 {
			if _, err := r.git("--no-replace-objects", "merge-base", "--is-ancestor", prev, m.Commit); err != nil {
				return fmt.Errorf("%s no longer contains %s", m.Branch, plan.Members[i-1].Branch)
			}
		}
		seen[m.Branch], numbers[m.Number], prev = true, true, m.Commit
	}
	tree, err := r.git("--no-replace-objects", "merge-tree", "--write-tree", base, prev)
	if err != nil || parents != base+" "+prev+" "+tree {
		return errors.New("the combined commit isn't a clean merge of the stack")
	}
	return nil
}

// consolidated says whether this is one pull request with a whole stack.
func (q Request) consolidated() bool { return q.Combines }

// StackSummary is attached only when the pinned member PRs still match.
type StackSummary struct {
	Approval string      `json:"approval"` // pending, consolidated, or individual
	Members  []StackPull `json:"members"`
}

type StackPull struct {
	Branch   string `json:"branch"`
	SHA      string `json:"sha"`
	PR       int    `json:"pr"`
	Base     string `json:"base"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Approved bool   `json:"approved"`
}

// Approval covers the exact combined pull request or every original PR. Neither
// overrides a draft, a change request, a stale head or an unrelated PR.
func (l *lander) stackApproval(u *unlanded, head string, q Request) (*Verdict, error) {
	return l.inspectStack(u, head, q, nil)
}

// The dashboard uses the same validation and review decisions as landing.
// A stack that changed must never hide an independent review request.
func (l *lander) inspectStack(u *unlanded, head string, q Request, summary *StackSummary) (*Verdict, error) {
	hold := func(why string) (*Verdict, error) { return &Verdict{Why: why}, nil }
	pulls := l.report.Pulls
	if pulls == nil || pulls.Error != "" {
		return hold("waiting for current pull requests for the stack")
	}
	if err := l.repo.checkCombined(q.plan, l.branch, head); err != nil {
		return hold(err.Error())
	}
	utility := *q.plan.Combined
	all := append(slices.Clone(q.plan.Members), utility)
	included := map[string]bool{}
	var missing []string
	var members []StackPull
	combined := false
	for _, m := range all {
		open := pulls.Open[m.Branch]
		if u.tips[m.Branch] != m.Commit {
			return hold(fmt.Sprintf("%s changed or landed after the stack was made ready", m.Branch))
		}
		if open.Number != m.Number || open.Into != m.Into || open.Head != m.Commit || !strings.EqualFold(open.URL, m.URL) {
			return hold(fmt.Sprintf("waiting for matching head, base and repository on pull request #%d", m.Number))
		}
		included[m.Branch] = true
		if open.Draft {
			return hold(fmt.Sprintf("pull request #%d is still a draft", m.Number))
		}
		approved := false
		for _, review := range open.Reviews {
			if review.Says == adapter.Changes {
				return &Verdict{Why: fmt.Sprintf("%s asked for changes in pull request #%d", review.By, m.Number), Refused: true}, nil
			}
			if review.Says == adapter.Approved && review.Commit == m.Commit {
				approved = true
			}
		}
		if m.Branch == q.Branch {
			combined = approved
			continue
		}
		if summary != nil {
			members = append(members, StackPull{m.Branch, m.Commit, m.Number, m.Into, open.Title, open.URL, approved})
		}
		if !approved {
			missing = append(missing, fmt.Sprintf("#%d", m.Number))
		}
	}
	for name, open := range pulls.Open {
		if !included[name] && u.tips[name] != "" && u.has(q.SHA, name) {
			return hold(fmt.Sprintf("pull request #%d is included but missing from the stack", open.Number))
		}
	}
	if summary != nil {
		summary.Members = members
		switch {
		case combined:
			summary.Approval = "consolidated"
		case len(missing) == 0:
			summary.Approval = "individual"
		default:
			summary.Approval = "pending"
		}
	}
	if !combined && len(missing) > 0 {
		return hold(fmt.Sprintf("pull request #%d needs approval for the whole stack, or approve %s individually", utility.Number, strings.Join(missing, ", ")))
	}
	return nil, nil
}

// recentAnswer is how old an answer about pull requests may be when work lands.
const recentAnswer = 10 * time.Second

// recheck says whether work may still land. A review, a pull request or a member of a stack
// can change while checks run, so it asks the forge again before the normal last check of
// the remote refs.
func (l *lander) recheck(ctx context.Context, head string, work []Request) (bool, error) {
	stacked := slices.ContainsFunc(work, Request.consolidated)
	if !stacked && (l.report.Pulls == nil || time.Since(l.askPulls.at) < recentAnswer && !l.page.asksPulls(l.askPulls.at)) {
		return true, nil
	}
	scan, err := l.repo.scan(l.branch, head)
	if err != nil {
		return false, err
	}
	requests := scan.requests
	u, err := l.repo.indexTips(l.branch, head, scan)
	if err != nil {
		return false, err
	}
	config, err := l.repo.config(head)
	if err != nil {
		return false, err
	}
	l.askPulls = asking{}
	if err := l.learnPulls(ctx, config, u, requests); err != nil {
		return false, err
	}
	for _, q := range work {
		if !q.consolidated() {
			// What it builds on may be landing with it, so only its pull requests count. What
			// trib puts back or reverts by itself has none.
			if contains(requests, q.SHA) {
				if v, err := l.approval(u, config, head, q); err != nil || v != nil {
					return false, err
				}
			}
			continue
		}
		if v, err := l.waitsFor(u, config, head, q); err != nil || v != nil {
			return false, err
		}
	}
	return true, nil
}
