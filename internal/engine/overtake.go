package engine

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// overtakeEvery is how often trib looks for work that can overtake what it is checking.
const overtakeEvery = 3 * time.Second

// overtaking lands work that needs no check to run while others run for a batch.
type overtaking struct {
	preview *previewCheck
	*lander
	head  string               // where the branch is now
	batch string               // the batch, merged with all that has overtaken it
	runs  map[EvidenceKey]bool // the evidence that the batch will have if it passes
	seen  map[string]bool      // what couldn't overtake, by request and head
	count int                  // how much has landed
	quit  chan struct{}
	ask   context.Context // ends when the batch doesn't have to wait any more
	done  chan struct{}
}

// overtake starts looking for work that can land before a batch whose checks are about
// to run. That takes checks that declare their files, since the others have to run
// again after any change. The returned function stops it and gives the branch's newest commit.
func (l *lander) overtake(ctx context.Context, head, batch string, checks []plannedCheck) (stop func() string) {
	o := &overtaking{lander: l, head: head, batch: batch, runs: map[EvidenceKey]bool{}, seen: map[string]bool{},
		quit: make(chan struct{}), done: make(chan struct{})}
	ask, stopAsking := context.WithCancel(ctx)
	o.ask = ask
	declared := false
	for _, c := range checks {
		declared = declared || len(c.Files) > 0 && !c.all
		if c.evidence == "" || l.doubts(c) {
			o.runs[c.key] = true
		}
	}
	// While the branch is broken, or some of it is in quarantine, there is enough going on.
	if !declared || len(o.runs) == 0 || head == l.retry.commit || l.back != nil || l.report.Stopped != nil || l.report.Quarantine.open() {
		return l.keepAsking(ask, stopAsking, head)
	}
	go func() {
		defer close(o.done)
		for {
			err := o.settleBeside(ctx)
			if err == nil {
				err = o.look(ctx)
			}
			if err != nil {
				if ctx.Err() == nil {
					fmt.Fprintf(l.out, "can't land anything ahead of what is being checked: %v\n", err)
				}
				return
			}
			select {
			case <-o.quit:
				return
			case <-ctx.Done():
				return
			case <-l.probed:
			case <-time.After(overtakeEvery):
			}
			if err := l.repo.fetch(ctx, l.branch); err != nil {
				return // the batch will run into the same thing
			}
		}
	}()
	return func() string {
		stopAsking()
		close(o.quit)
		<-o.done
		o.collectPreview()
		l.batch.landed += o.count
		return o.head
	}
}

// keepAsking follows what happens to pull requests while checks run, which can take minutes.
func (l *lander) keepAsking(ctx context.Context, cancel func(), head string) (stop func() string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for l.report.Pulls != nil || len(l.probes) > 0 {
			if err := l.settleBeside(ctx); err != nil {
				if ctx.Err() == nil {
					fmt.Fprintf(l.out, "can't hand back what failed while checks run: %v\n", err)
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-l.probed:
				continue
			case <-time.After(overtakeEvery):
			}
			if l.report.Pulls == nil || !l.page.asksPulls(l.askPulls.at) {
				continue
			}
			err := l.lookAtPulls(ctx, head)
			if ctx.Err() == nil && err != nil {
				fmt.Fprintf(l.out, "can't follow pull requests while checks run: %v\n", err)
				return
			}
		}
	}()
	return func() string {
		cancel()
		<-done
		return head
	}
}

// settleBeside hands back what probes are done with while other work is being checked. If
// the line has to stop, that waits until those checks are over.
func (l *lander) settleBeside(ctx context.Context) error {
	if len(l.probes) == 0 {
		return nil
	}
	if stop, err := l.settle(); err != nil || stop != nil {
		return err
	}
	return l.publish(ctx)
}

func (l *lander) lookAtPulls(ctx context.Context, head string) error {
	requests, err := l.repo.requests(l.branch, head)
	if err != nil {
		return err
	}
	u, err := l.repo.unlanded(l.branch, head, requests)
	if err != nil {
		return err
	}
	if err := l.learn(ctx, head, u, requests); err != nil || ctx.Err() != nil {
		return err
	}
	return l.publish(ctx)
}

func (o *overtaking) stopped() bool {
	select {
	case <-o.quit:
		return true
	default:
		return false
	}
}

// look lands what can overtake the batch now.
func (o *overtaking) look(ctx context.Context) error {
	if now, err := o.repo.commit(remoteBranchRef(o.branch)); err != nil || now != o.head {
		return err // someone pushed to the branch, so the batch may have to start over
	}
	requests, err := o.repo.requests(o.branch, o.head)
	if err != nil {
		return err
	}
	u, err := o.repo.unlanded(o.branch, o.head, requests)
	if err != nil {
		return err
	}
	requests = o.line(u, requests)
	// These may have to wait for a branch below them, or for an approval.
	if err := o.learn(o.ask, o.head, u, requests); err != nil {
		return err
	}
	if o.ask.Err() != nil {
		return nil
	}
	if err := o.holdBack(u, o.head, requests); err != nil {
		return err
	}
	if err := o.publish(ctx); err != nil {
		return err
	}
	clock := landingClock{start: time.Now()}
	tip, batch := o.head, o.batch
	var work []Request
	var trees []string
	for _, q := range requests {
		if o.stopped() {
			break // the batch shouldn't have to wait for this
		}
		if o.seen[q.SHA+o.head] || o.report.blocked(q) || !o.stands(q, work) {
			continue
		}
		next, err := o.with(tip, q, nil)
		if err != nil {
			return err
		}
		var both *overtakeCandidate
		if next.ready() {
			// The batch has to be able to land on top of it, without running anything else.
			if both, err = o.with(batch, q, o.runs); err != nil {
				return err
			}
		}
		if !both.ready() {
			o.tryPreview(batch, q, both)
			o.seen[q.SHA+o.head] = true
			continue
		}
		tip, batch = next.plan.target, both.plan.target
		work, trees = append(work, q), append(trees, next.tree)
	}
	if len(work) == 0 {
		return nil
	}
	landing, run := o.head, newRun("", o.head).ID
	for i, q := range work {
		if landing, err = o.commitTimed(clock, trees[i], landing, q, len(work), run, nil); err != nil {
			return err
		}
	}
	if moved, err := o.push(ctx, o.head, landing, work...); err != nil || moved {
		return err
	}
	o.head, o.batch, o.count = landing, batch, o.count+len(work)
	fmt.Fprintf(o.out, "landed %s on %s as %s, ahead of what is being checked\n", describe(work), o.branch, short(landing))
	return nil
}

// An overtakeCandidate belongs to one evaluation of a request against one base.
type overtakeCandidate struct {
	tree        string
	plan        *plan
	needsChecks bool
}

func (c *overtakeCandidate) ready() bool {
	return c != nil && !c.needsChecks
}

// with merges a candidate and plans its checks. A candidate that needs more
// checks can still be used for a preview.
func (o *overtaking) with(commit string, q Request, running map[EvidenceKey]bool) (*overtakeCandidate, error) {
	tree, why, err := o.repo.merge(commit, q.SHA, o.branch)
	if err != nil || why != "" {
		return nil, err
	}
	p, err := o.planCandidate(commit, q, tree)
	if err != nil || p == nil {
		return nil, err
	}
	needsChecks := slices.ContainsFunc(p.checks, func(c plannedCheck) bool {
		return !running[c.key] && (c.evidence == "" || o.doubts(c))
	})
	return &overtakeCandidate{tree: tree, plan: p, needsChecks: needsChecks}, nil
}

func (o *overtaking) planCandidate(commit string, q Request, tree string) (*plan, error) {
	config, err := o.repo.config(tree)
	if err != nil {
		return nil, nil // landing it says what is wrong
	}
	stage, err := config.Stage(o.stage)
	if err != nil || stage.Environment != "" {
		return nil, nil
	}
	tip, err := o.repo.commitLanding(tree, commit, q, 0, nil)
	if err != nil {
		return nil, err
	}
	return o.planCommit(tip, config, stage)
}
