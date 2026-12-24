package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

const (
	stackPrefix     = "stack-merge-external-"
	stackCapability = "stackit-preparation-v1"
	stackTrailer    = "Stackit-Preparation: "
)

// Field order is part of Stackit 0.32's canonical preparation and branch name.
type stackRevision struct {
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
}
type stackMember struct {
	stackRevision
	PR   int    `json:"pr"`
	Base string `json:"base"`
}
type preparation struct {
	Version    int           `json:"version"`
	Repository string        `json:"repository"`
	Base       stackRevision `json:"base"`
	Members    []stackMember `json:"members"`
}

func (p preparation) branch() string {
	p.Base.SHA = ""
	data, _ := json.Marshal(p)
	return fmt.Sprintf("%s%x", stackPrefix, sha256.Sum256(data))
}

// The trailer is only a claim. Rebuild the merge and check both parents,
// the captured trunk and each link in the proposed stack independently.
func (r Repo) preparation(branch, sha, target, head string) (preparation, error) {
	var p preparation
	raw, err := r.git("--no-replace-objects", "show", "-s", "--format=%P %T%n%B", sha)
	if err != nil {
		return p, err
	}
	header, msg, _ := strings.Cut(raw, "\n")
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	data, ok := strings.CutPrefix(lines[len(lines)-1], stackTrailer)
	if !ok || strings.Count(strings.ToLower(msg), "stackit-preparation:") != 1 || json.Unmarshal([]byte(data), &p) != nil {
		return p, errors.New("missing or malformed Stackit preparation")
	}
	// Recovery can derive the utility name from a GitHub pull ref even after deletion.
	if branch == "" {
		branch = p.branch()
	}
	canonical, _ := json.Marshal(p)
	if data != string(canonical) || p.Version != 1 || p.Base.Branch != target || p.Repository == "" || !isID(p.Base.SHA) || len(p.Base.SHA) != len(sha) || len(p.Members) == 0 || branch != p.branch() {
		return p, errors.New("invalid Stackit preparation or target")
	}
	if _, err := r.git("--no-replace-objects", "merge-base", "--is-ancestor", p.Base.SHA, head); err != nil {
		return p, errors.New("prepared base is no longer on " + target)
	}
	seen := map[string]bool{branch: true, target: true}
	numbers := map[int]bool{}
	prev := p.Base
	for i, m := range p.Members {
		if m.Base != prev.Branch || m.Branch == "" || seen[m.Branch] || numbers[m.PR] || m.PR <= 0 || !isID(m.SHA) || len(m.SHA) != len(sha) || m.SHA == prev.SHA {
			return p, errors.New("invalid Stackit member chain")
		}
		if i > 0 {
			if _, err := r.git("--no-replace-objects", "merge-base", "--is-ancestor", prev.SHA, m.SHA); err != nil {
				return p, fmt.Errorf("%s no longer contains %s", m.Branch, prev.Branch)
			}
		}
		seen[m.Branch], numbers[m.PR], prev = true, true, m.stackRevision
	}
	tree, err := r.git("--no-replace-objects", "merge-tree", "--write-tree", p.Base.SHA, prev.SHA)
	if err != nil || header != p.Base.SHA+" "+prev.SHA+" "+tree {
		return p, errors.New("prepared parents or tree differ from the clean stack merge")
	}
	return p, nil
}

func (q Request) consolidated() bool { return strings.HasPrefix(q.Branch, stackPrefix) }

// StackSummary is attached only when the pinned member PRs still match.
type StackSummary struct {
	Approval string      `json:"approval"` // pending, consolidated, or individual
	Members  []StackPull `json:"members"`
}

type StackPull struct {
	stackMember
	Title    string `json:"title"`
	URL      string `json:"url"`
	Approved bool   `json:"approved"`
}

// Approval covers the exact utility PR or every original PR. Neither
// overrides a draft, a change request, a stale head or an unrelated PR.
func (l *lander) stackApproval(u *unlanded, head string, q Request) (*Verdict, error) {
	return l.inspectStack(u, head, q, nil)
}

// The dashboard uses the same validation and review decisions as landing.
// A mismatched preparation must never hide an independent review request.
func (l *lander) inspectStack(u *unlanded, head string, q Request, summary *StackSummary) (*Verdict, error) {
	hold := func(why string) (*Verdict, error) { return &Verdict{Why: why}, nil }
	pulls := l.report.Pulls
	if pulls == nil || pulls.Error != "" {
		return hold("waiting for current pull requests for the Stackit consolidation")
	}
	p, err := l.repo.preparation(q.Branch, q.SHA, l.branch, head)
	if err != nil {
		return hold(err.Error())
	}
	if q.marker == "" {
		return hold("use trib land --stack to submit a prepared stack")
	}
	marker, err := l.repo.git("show", "-s", "--format=%(trailers:key=Trib-Stackit-PR,valueonly)", q.marker)
	if err != nil {
		return nil, err
	}
	utility := pulls.Open[q.Branch]
	if utility.Number <= 0 || strings.TrimSpace(marker) != fmt.Sprint(utility.Number) {
		return hold("waiting for the pinned Stackit consolidation PR")
	}
	all := append(slices.Clone(p.Members), stackMember{stackRevision{q.Branch, q.SHA}, utility.Number, l.branch})
	included := map[string]bool{}
	var missing []string
	var members []StackPull
	combined := false
	for _, m := range all {
		open := pulls.Open[m.Branch]
		if u.tips[m.Branch] != m.SHA {
			return hold(fmt.Sprintf("%s changed or landed after preparation", m.Branch))
		}
		if open.Number != m.PR || open.Into != m.Base || open.Head != m.SHA || !strings.EqualFold(open.URL, fmt.Sprintf("https://%s/pull/%d", p.Repository, m.PR)) {
			return hold(fmt.Sprintf("waiting for matching head, base and repository on pull request #%d", m.PR))
		}
		included[m.Branch] = true
		if open.Draft {
			return hold(fmt.Sprintf("pull request #%d is still a draft", m.PR))
		}
		approved := false
		for _, review := range open.Reviews {
			if review.Says == adapter.Changes {
				return &Verdict{Why: fmt.Sprintf("%s asked for changes in pull request #%d", review.By, m.PR), Refused: true}, nil
			}
			if review.Says == adapter.Approved && review.Commit == m.SHA {
				approved = true
			}
		}
		if m.Branch == q.Branch {
			combined = approved
			continue
		}
		if summary != nil {
			members = append(members, StackPull{m, open.Title, open.URL, approved})
		}
		if !approved {
			missing = append(missing, fmt.Sprintf("#%d", m.PR))
		}
	}
	for name, open := range pulls.Open {
		if !included[name] && u.tips[name] != "" && u.has(q.SHA, name) {
			return hold(fmt.Sprintf("pull request #%d is included but missing from the preparation", open.Number))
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
	requests, _, err := l.repo.scan(l.branch, head)
	if err != nil {
		return false, err
	}
	u, err := l.repo.unlanded(l.branch, head, requests)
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
