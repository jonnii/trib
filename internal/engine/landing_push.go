package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jonnii/trib/internal/git"
)

// push moves the branch on from head to a commit that follows it, unless someone else
// moved it first. The report that this ends the checking goes along with it.
func (l *lander) push(ctx context.Context, head, commit string, work ...Request) (moved bool, err error) {
	if ok, err := l.recheck(ctx, head, work); !ok || err != nil {
		return !ok, err
	}
	if l.hotfix != "" {
		if moved, err := l.movedOn(ctx, head); moved || err != nil {
			return moved, err
		}
	}
	data, err := json.Marshal(l.report.afterLanding(work))
	if err != nil {
		return false, err
	}
	deletes, changed, err := l.guardRequests(ctx, work)
	if changed || err != nil {
		return changed, err
	}
	// The work can have commits that someone pushed to the branch meanwhile. Git would take
	// that for a fast-forward, but then the branch's first parents would pass those by.
	old := head
	if l.hotfix != "" {
		if old, err = l.repo.ref(l.repo.at(l.branch)); err != nil {
			return false, err
		}
	}
	tx := git.Transaction{{Ref: git.Branch(l.branch), Old: old, New: commit}}
	report := string(data)
	if err := l.share(ctx, report, append(tx, deletes...), !landsOnly(work)); err != nil {
		if moved, err := l.recoverPush(ctx, head, commit, report, err); moved || err != nil {
			return moved, err
		}
	}
	l.report.First = l.report.firstWithout(work)
	return false, nil
}

// landsOnly says whether a push does no more than land what others handed over. An older trib
// watch may still finish that after a newer one took over. What it does about a broken branch
// only makes sense along with its report.
func landsOnly(work []Request) bool {
	return len(work) > 0 && !slices.ContainsFunc(work, func(q Request) bool { return q.reverts != "" || len(q.restores) > 0 })
}

// afterLanding builds the report to publish atomically with a landing.
// An overtaking push leaves the active batch intact. Match the handover
// because a retry can submit the same commit under a new request ID.
func (r QueueReport) afterLanding(work []Request) QueueReport {
	if r.Checking == nil || slices.ContainsFunc(work, func(q Request) bool { return q.id() == r.Checking.Request }) {
		r.Checking, r.With, r.Run = nil, nil, nil
	}
	r.Error = ""
	r.First = r.firstWithout(work)
	return r
}

// recoverPush distinguishes a rejected push, a lost reply and a concurrent
// update. The remote may already have advanced beyond our landing.
func (l *lander) recoverPush(ctx context.Context, head, commit, report string, pushErr error) (moved bool, err error) {
	if err := l.repo.fetch(ctx, l.branch); err != nil {
		return false, errors.Join(pushErr, err)
	}
	now, err := l.repo.newest(l.branch)
	if err != nil {
		return false, err
	}
	if now == head {
		return false, pushErr // the branch didn't move, so that isn't the reason
	}
	if on, err := l.repo.contains(now, commit); err != nil {
		return false, err
	} else if on {
		l.published = report
		return false, nil // it got there, and only the answer was lost
	}
	fmt.Fprintf(l.out, "%s moved in the meantime, trying again\n", l.branch)
	return true, nil
}
