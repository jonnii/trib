package engine

import (
	"io"
	"slices"
	"time"
)

// A preview belongs to one active batch. Only its owner reads the result,
// after the ordinary checks have stopped writing to the pass cache.
type previewCheck struct {
	key    string
	done   chan struct{}
	result Result
}

type previewBackend interface {
	Backend
	spare() bool
}

// tryPreview runs after the normal approval and dependency filters. Never
// speculate about a conflict, a hotfix, or a change to check configuration.
func (o *overtaking) tryPreview(batch string, q Request) {
	if !o.lookahead || o.preview != nil || o.clean || o.ask.Err() != nil || o.report.Checking == nil || q.id() == o.report.Checking.Request || slices.Contains(o.report.With, q.id()) || len(q.mends) > 0 || q.reverts != "" || len(q.restores) > 0 {
		return
	}
	pool, ok := o.backend.(previewBackend)
	if !ok || !pool.spare() {
		return
	}
	tree, why, err := o.repo.merge(batch, q.SHA, o.branch)
	if err != nil || why != "" {
		return
	}
	if _, err = o.repo.git("diff", "--quiet", batch, tree, "--", "trib.yaml"); err != nil {
		return
	}
	config, err := o.repo.config(tree)
	if err != nil {
		return
	}
	stage, err := config.Stage(o.stage)
	if err != nil || stage.Environment != "" {
		return
	}
	tip, err := o.repo.commitLanding(tree, batch, q, 0, nil)
	if err != nil {
		return
	}
	plan, err := o.planCommit(tip, config, stage)
	if err != nil {
		return
	}
	// Try the shortest check first, making it likelier to finish before the
	// current batch. Don't run anything already covered by this batch.
	var pick *plannedCheck
	var duration float64
	for i, c := range plan.checks {
		if c.evidence != "" || o.runs[c.key] || o.doubts(c) {
			continue
		}
		d := typicalDuration(c.name, plan.timings)
		if pick == nil || d > 0 && (duration == 0 || d < duration) {
			pick, duration = &plan.checks[i], d
		}
	}
	if pick == nil {
		return
	}
	job, err := o.job(*pick, tip)
	if err != nil {
		return
	}
	job.Aside, job.Once, job.speculative = true, true, true
	preview := &previewCheck{key: pick.key, done: make(chan struct{})}
	o.preview = preview
	go func() {
		defer close(preview.done)
		if result, err := pool.Run(o.ask, job, io.Discard); err == nil && result.Passed {
			preview.result = result
		}
	}()
}

func (o *overtaking) collectPreview() {
	if o.preview == nil {
		return
	}
	<-o.preview.done
	if !o.preview.result.Passed {
		return
	}
	if o.passed == nil {
		o.passed = map[string]time.Duration{}
	}
	o.passed[o.preview.key] = o.preview.result.Run
}

// Avoid planning when all machines are occupied. Admission is checked
// again under the pool lock when the job actually arrives.
func (p *Pool) spare() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.waiting) > 0 {
		return false
	}
	for _, w := range p.workers {
		if !w.closing && w.asks != nil && w.busy == 0 {
			return true
		}
	}
	return false
}
