package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/jonnii/trib/internal/git"
)

// BranchProgress describes one committed tip or a request below it.
type BranchProgress struct {
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
	State  string `json:"state"`
	Why    string `json:"why,omitempty"`
	Next   string `json:"next,omitempty"`
}

// Reconcile refreshes the target and queue once for all selected branches.
// It never switches branches, submits work or rewrites local history.
func (t *Reader) Reconcile(ctx context.Context, target string, branches []string) ([]BranchProgress, error) {
	if len(branches) == 0 {
		on, err := t.repo.commands().CurrentBranch(ctx)
		if err != nil {
			return nil, fmt.Errorf("name a local branch to reconcile: %w", err)
		}
		branches = []string{on}
	}
	ref, _, err := t.sync(ctx, target)
	if err != nil {
		return nil, err
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	q, err := t.repo.queueProgress(target, head)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var rows []BranchProgress
	for _, branch := range branches {
		tip, err := t.repo.ref(git.Branch(branch).String())
		if err != nil {
			return nil, err
		}
		if tip == "" {
			return nil, fmt.Errorf("no local branch %q", branch)
		}
		// Walk the local history once, even when many other tasks are queued.
		commits, err := t.repo.git("rev-list", head+".."+tip)
		if err != nil {
			return nil, err
		}
		if commits == "" {
			rows = append(rows, BranchProgress{Branch: branch, SHA: tip, State: "landed"})
			continue
		}
		pending := map[string]bool{}
		for sha := range strings.FieldsSeq(commits) {
			pending[sha] = true
		}
		submitted := false
		for _, r := range q.Requests {
			if !pending[r.SHA] {
				continue
			}
			submitted = submitted || r.SHA == tip && r.work() == branch
			if seen[r.Branch] {
				continue
			}
			seen[r.Branch] = true
			rows = append(rows, q.progress(r))
		}
		if !submitted {
			rows = append(rows, BranchProgress{Branch: branch, SHA: tip, State: "unsubmitted"})
		}
	}
	return rows, nil
}

func (q *Queue) progress(r Request) BranchProgress {
	row := BranchProgress{Branch: r.work(), SHA: r.SHA, State: string(r.State), Why: r.Why, Next: r.Next}
	if r.State == QueueStateWaiting {
		row.State = "queued"
	}
	if row.Why == "" {
		if q.Error != "" {
			row.Why = q.Error
		} else if q.Pause.landing() {
			row.Why = q.Pause.LandingText()
		} else if q.Stopped != nil {
			row.Why = q.Stopped.String()
		}
	}
	return row
}
