package engine

import (
	"context"
	"fmt"
	"slices"
)

// EarlyPass is a commit that passed a stage's checks in its environment before it had passed
// the stage before. An environment can move on while a slow stage is still at it, and then
// nobody could check that commit there any more. It counts once the other stage has passed
// it too, whatever runs there by then.
//
// These are part of the stage's report, which can get lost. Then the commit has to run there
// again, as if it had never been checked.
//
// The same goes for a stage with lands, where a commit counts once it has landed work.
type EarlyPass struct {
	Commit string `json:"commit"`
	// Keys are those of the checks that passed. If the stage asks for others by the time
	// this could count, it doesn't.
	Keys []string `json:"keys"`
}

// keepEarly is how many a report has.
const keepEarly = 50

func (r *reporter) passedEarly(p *plan) {
	pass := EarlyPass{Commit: p.target}
	for _, c := range p.checks {
		pass.Keys = append(pass.Keys, string(c.key))
	}
	r.update(func(rep *Report) {
		rest := slices.DeleteFunc(slices.Clone(rep.Early), func(e EarlyPass) bool { return e.Commit == p.target })
		rep.Early = append([]EarlyPass{pass}, rest...)
		rep.Early = rep.Early[:min(len(rep.Early), keepEarly)]
	})
}

// earlyPasses also asks what others reported, if this doesn't report on the stage.
func (t *Trib) earlyPasses(stage string) []EarlyPass {
	if r := t.live; r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.stage == stage {
			return slices.Clone(r.report.Early)
		}
	}
	rep, _ := t.repo.report(stage)
	return rep.Early
}

// covers says whether all of a stage's checks passed.
func (e EarlyPass) covers(checks []plannedCheck) bool {
	return !slices.ContainsFunc(checks, func(c plannedCheck) bool { return !slices.Contains(e.Keys, string(c.key)) })
}

// planEarly plans to check what an environment runs, though that lacks something and can't
// pass yet. Once that is done, there is only something to wait for.
func (t *Trib) planEarly(running, lacks string, config *Config, stage Stage) (*plan, error) {
	p, err := t.planCommit(running, config, stage)
	if err != nil {
		return nil, err
	}
	p.early, p.lacks = true, lacks
	waiting := fmt.Sprintf("it is running %s, which hasn't %s", short(running), lacks)
	done := slices.ContainsFunc(t.earlyPasses(stage.Name), func(e EarlyPass) bool { return e.Commit == running && e.covers(p.checks) })
	if done {
		waiting = fmt.Sprintf("it is running %s, which passed here but hasn't %s", short(running), lacks)
	}
	if done || p.pending == 0 {
		wait := &plan{waiting: waiting, stage: stage, tagRaw: p.tagRaw, tagged: p.tagged}
		if done && lacks == lacksLanding {
			wait.landing = running
		}
		return wait, nil
	}
	return p, nil
}

// countEarly records the early passes of commits that lack nothing by now, and forgets those
// that never will count.
func (t *Trib) countEarly(ctx context.Context, branch, ref string, config *Config, stage Stage, shared bool) error {
	all := t.earlyPasses(stage.Name)
	if len(all) == 0 {
		return nil
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return err
	}
	before, _ := config.Before(stage)
	passes, err := t.repo.stagePasses(before)
	if err != nil {
		return err
	}
	// The oldest first, so that the tag moves through them in order.
	for _, e := range slices.Backward(all) {
		commit, lacks, err := t.eligible(config, stage, head, passes, e.Commit)
		if err != nil {
			return err
		}
		if lacks != "" {
			continue
		}
		if commit != "" {
			checks, err := t.planChecks(config, stage, e.Commit, nil)
			if err != nil {
				return err
			}
			p, err := t.place(commit, stage)
			if err != nil {
				return err
			}
			if p.pending > 0 && e.covers(checks) {
				if err := t.pass(ctx, branch, p, shared); err != nil {
					return err
				}
			}
		}
		t.live.update(func(rep *Report) {
			rep.Early = slices.DeleteFunc(slices.Clone(rep.Early), func(o EarlyPass) bool { return o.Commit == e.Commit })
		})
	}
	return nil
}
