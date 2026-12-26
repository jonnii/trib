package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// makeUp starts running the checks that hotfixes landed without, one hotfix at a time.
func (s *stageHotfixes) makeUp(ctx context.Context, ref, tip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return nil
	}
	_, own, err := s.repo.offLine(tip, ref)
	if err != nil {
		return err
	}
	for _, commit := range own {
		if run := s.kept.run(commit); run != nil && run.Ended != nil {
			continue
		}
		skipped, _, err := s.repo.skips(commit)
		if err != nil {
			return err
		}
		config, err := s.repo.config(commit)
		if err != nil {
			return err
		}
		rules, err := s.repo.hotfixRules(ref, s.hotfix, commit)
		if err != nil {
			return err
		}
		stages, err := rules.after(config, skipped)
		if err != nil {
			return err
		}
		if len(stages) == 0 {
			continue
		}
		t := newTrib(s.repo, s.unhurried, s.out)
		found, _, err := t.evidence(commit)
		if err != nil {
			return err
		}
		var checks []plannedCheck
		for _, stage := range stages {
			more, err := t.planChecks(config, stage, commit, found)
			if err != nil {
				return err
			}
			checks = append(checks, more...)
		}
		if err := s.noteRun(ctx, hotfixRun{Commit: commit, Checks: checkStatuses(checks)}); err != nil {
			return err
		}
		fmt.Fprintf(s.out, "%s: running what the hotfix %s landed without\n", s.hotfix, short(commit))
		s.busy = true
		s.wg.Go(func() { s.runSkipped(ctx, t, commit, checks) })
		return nil
	}
	return nil
}

func (s *stageHotfixes) runSkipped(ctx context.Context, t *Trib, commit string, checks []plannedCheck) {
	run := hotfixRun{Commit: commit, Checks: checkStatuses(checks)}
	var mu sync.Mutex
	_, err := t.runChecks(ctx, commit, checks, func(i int, change func(*CheckStatus)) {
		mu.Lock()
		defer mu.Unlock()
		change(&run.Checks[i])
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	if s.kept.run(commit) == nil {
		// A rollback or replacement retired this branch while the checks ran.
		return
	}
	var f *failure
	if errors.As(err, &f) && f.untold != nil {
		f, err = nil, f.untold // what couldn't tell isn't made up for yet
	}
	if err != nil && f == nil && !errors.As(err, &f) {
		if ctx.Err() == nil {
			fmt.Fprintf(s.out, "couldn't run what the hotfix %s landed without, trying again: %v\n", short(commit), err)
		}
		return
	}
	if f != nil {
		run.Log = tail(f.output)
		fmt.Fprintf(s.out, "the hotfix %s fails %s, which it landed without\n", short(commit), strings.Join(names(f.checks), ", "))
	}
	for i := range run.Checks {
		if run.Checks[i].Evidence != "" {
			run.Checks[i].State = "passed"
		}
	}
	now := time.Now().UTC()
	run.Ended = &now
	if err := s.noteRun(ctx, run); err != nil && ctx.Err() == nil {
		fmt.Fprintf(s.out, "couldn't write down how the hotfix %s did: %v\n", short(commit), err)
	}
}

// noteRun puts a run into the report. It needs mu.
func (s *stageHotfixes) noteRun(ctx context.Context, run hotfixRun) error {
	next := hotfixReport{Running: s.kept.Running, Runs: slices.Clone(s.kept.Runs)}
	if old := next.run(run.Commit); old != nil {
		*old = run
	} else {
		next.Runs = append(next.Runs, run)
	}
	return s.keep(ctx, next, nil)
}
