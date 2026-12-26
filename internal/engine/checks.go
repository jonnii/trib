package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/trace"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

// A queued backend closes queued as soon as it has accepted a job. That
// lets the next check start without waiting for this one to finish.
type queuedBackend interface {
	runQueued(context.Context, Job, io.Writer, chan<- struct{}) (Result, error)
}

// runChecks runs the checks that have no evidence, all at once, and returns a
// trailer for each. note hears how each one is getting on, unless it is nil. It lets every check finish, so one run reports every failure.
func (t *Trib) runChecks(ctx context.Context, commit string, checks []plannedCheck, note func(int, func(*CheckStatus))) ([]string, error) {
	return checkRun{Trib: t}.execute(ctx, commit, checks, note)
}

// A commit worker reports failures to its waiting client and saves passes
// across invocations. A watcher only reuses passes within its own process.
type checkRun struct {
	*Trib
	shared  *runningChecks
	persist bool
	// onFailure hears of a failure at once, and again when it is sure.
	onFailure func(check string, sure bool)
	// base is the commit below the staged files, to find out whether what fails with them
	// also does without. It is empty if there is nothing to compare with.
	base string
	// grace is how long the other checks still get after one has failed, or as long as the
	// run took until then, if that is more. So whoever has to mend it hears about whatever
	// fails about as quickly. Zero lets every check finish.
	grace time.Duration
}

// failGrace is that for work that is about to land.
const failGrace = 10 * time.Second

// quickCheck is how long a check can usually take to go on after that, and how long it then
// gets. If it fails too, it is the one that trib compares with the branch.
const quickCheck = 30 * time.Second

// worthwhile says whether a check can still show sooner than those that failed whether work
// is to blame.
func (c plannedCheck) worthwhile(failed []plannedCheck) bool {
	return c.telling && c.typical > 0 && c.typical <= quickCheck.Seconds() &&
		!slices.ContainsFunc(failed, func(f plannedCheck) bool { return f.typical > 0 && f.typical <= c.typical })
}

// runLanding runs checks that decide whether work can land, which it can't if any fails.
func (t *Trib) runLanding(ctx context.Context, commit string, checks []plannedCheck, note func(int, func(*CheckStatus))) ([]string, error) {
	return checkRun{Trib: t, grace: t.grace}.execute(ctx, commit, checks, note)
}

func (t checkRun) execute(ctx context.Context, commit string, checks []plannedCheck, note func(int, func(*CheckStatus))) ([]string, error) {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards t.out and errs
		errs     []error
		failed   []plannedCheck
		twice    = true
		printed  strings.Builder
		trailers = make([]string, len(checks))
		started  = time.Now()
		late     bool // the checks that still run are stopped, unless they are worthwhile
		cut      = make([]bool, len(checks))
		stopped  []string
		before   []string // those that failed also fail without the change
	)
	whole := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctxs, stops := make([]context.Context, len(checks)), make([]func(), len(checks))
	for i := range checks {
		ctxs[i], stops[i] = context.WithCancel(ctx)
	}
	trim := func(all bool) { // needs the lock
		for i, c := range checks {
			if all || !c.worthwhile(failed) {
				cut[i] = true
				stops[i]()
			}
		}
	}
	hurry := func() { // needs the lock
		if late {
			trim(false)
		}
		if t.grace == 0 || len(failed) != 1 {
			return
		}
		later := func(d time.Duration, do func()) {
			time.AfterFunc(d, func() {
				mu.Lock()
				defer mu.Unlock()
				do()
			})
		}
		later(max(t.grace, time.Since(started)), func() {
			late = true
			trim(false)
			later(quickCheck, func() { trim(true) })
		})
	}
	if note == nil {
		note = func(int, func(*CheckStatus)) {}
	}
	queue, _ := t.backend.(queuedBackend)
	order := make([]int, len(checks))
	for i := range order {
		order[i] = i
	}
	longest := 0.0
	for _, c := range checks {
		longest = max(longest, c.typical)
	}
	place := func(c plannedCheck) scheduler.Priority {
		return scheduler.Priority{Quick: scheduler.Quick(c.typical, longest), TypicalSeconds: c.typical}
	}
	if queue != nil {
		// Keep progress and trailers in configuration order.
		slices.SortStableFunc(order, func(i, j int) int {
			a, b := place(checks[i]), place(checks[j])
			switch {
			case a.Before(b):
				return -1
			case b.Before(a):
				return 1
			}
			return 0
		})
	}
	for _, i := range order {
		c := checks[i]
		logger := jobLogger(t.logger, c.jobFor(commit))
		// A pass is remembered so that retrying a refused push doesn't repeat it.
		mu.Lock()
		last, seen := t.history.passed[c.key]
		mu.Unlock()
		seen = seen && t.muted(c.name, last.muted)
		// Unless it turned out that this check can pass when it shouldn't.
		distrusted := t.doubts(c)
		if seen && !distrusted {
			note(i, func(s *CheckStatus) { s.State, s.Reused = CheckStatePassed, true })
			if c.evidence == "" {
				mu.Lock()
				trailers[i] = t.history.trailer(c)
				mu.Unlock()
			}
			skipped := logger.With("event", "check.skipped", "reason", "history", "previous_run_ms", last.took.Milliseconds())
			if t.persist {
				mu.Lock()
				skipped.Info("Check skipped", linef("  skip  %-12s already passed here, in %s", c.name, round(last.took)))
				mu.Unlock()
			} else {
				skipped.Info("Check skipped")
			}
			continue
		}
		if c.evidence != "" && !distrusted {
			mu.Lock()
			logger.Info("Check skipped", "event", "check.skipped", "reason", "evidence", "evidence_commit", c.evidence,
				linef("  skip  %-12s already passed, evidence in %s", c.name, short(c.evidence)))
			mu.Unlock()
			continue
		}
		t.giveWay()
		turn := func(running bool) {
			state, started := CheckStateWaiting, (*time.Time)(nil)
			if running {
				now := time.Now()
				state, started = CheckStateRunning, &now
			}
			note(i, func(s *CheckStatus) { s.State, s.Started, s.Evidence, s.Reused = state, started, "", false })
		}
		turn(!saysTurns(t.backend))
		// Wait only for submission, never for a result. Launch order alone
		// cannot ensure that the first job in it reaches an idle worker first.
		var queued chan struct{}
		if queue != nil && c.typical > 0 && len(c.Needs) == 0 {
			queued = make(chan struct{})
		}
		wg.Go(func() {
			ctx, task := trace.NewTask(ctxs[i], "check "+c.name)
			defer task.End()
			// Wait before taking a local slot. A concurrent commit in another
			// worktree may have passed since we read the history. Only a pass
			// can replace our own run, and only under the usual trust rules.
			if local, ok := t.backend.(*Local); ok && local.budget != nil && t.persist && !t.clean && !distrusted && !c.outside {
				lock, err := t.repo.claimCheck(ctx, c.key)
				if err != nil {
					mu.Lock()
					if cut[i] && whole.Err() == nil {
						stopped = append(stopped, c.name)
					} else {
						errs = append(errs, fmt.Errorf("waiting for %s: %w", c.name, err))
					}
					mu.Unlock()
					return
				}
				defer lock.Close()
				history, err := t.repo.remembered()
				if last, ok := history.passed[c.key]; err == nil && ok && t.muted(c.name, last.muted) {
					mu.Lock()
					trailers[i] = history.trailer(c)
					fmt.Fprintf(t.out, "  skip  %-12s passed in another local check, in %s\n", c.name, round(last.took))
					mu.Unlock()
					note(i, func(s *CheckStatus) { s.State, s.Reused = CheckStatePassed, true })
					return
				}
			}
			var output bytes.Buffer
			job, err := t.job(ctx, c, commit)
			if job.Commit != "" && job.Commit != commit {
				logger = logger.With("job_commit", job.Commit)
			}
			job.Turn = turn
			// To make sure of a failure, it has to happen without what earlier runs left.
			job.Keep, job.Once, job.Forget = c.keep && !t.clean && !distrusted && !c.second, c.once, distrusted
			mu.Lock()
			if t.stale[c.name] && !c.second {
				delete(t.stale, c.name)
				job.Forget = true
			}
			mu.Unlock()
			if t.tapes != nil && err == nil {
				job.Tape = t.tapes.open(job)
				note(i, func(s *CheckStatus) { s.Tape = job.Tape.id })
			}
			doubted := false
			job.Sure = t.persist // so that nobody looks into a fluke
			if t.persist {
				job.Doubt = func(output []byte, took time.Duration) {
					mu.Lock()
					defer mu.Unlock()
					doubted = true
					fmt.Fprintf(t.out, "  FAIL  %-12s run %s\n%s        making sure: running %s again from nothing\n",
						c.name, round(took), output, c.name)
					if t.onFailure != nil {
						t.onFailure(c.name, false)
					}
				}
			}
			var res Result
			if err == nil {
				if queued != nil {
					first := place(c)
					job.Quick, job.TypicalSeconds = first.Quick, first.TypicalSeconds
				}
				if t.persist {
					// Nothing else waits, so a moment more is better than no commit.
					res, err = persevere(ctx, func() (Result, error) {
						output.Reset()
						return t.backend.Run(ctx, job, &output)
					}, func(u *Untold, wait time.Duration) {
						mu.Lock()
						defer mu.Unlock()
						doubted = false
						fmt.Fprintf(t.out, "  none  %v\n        trying again in %s\n", u, wait)
					})
				} else if t.shared != nil && !c.outside && !job.Forget && job.Hurry == nil {
					res, err = t.shared.run(ctx, t.backend, queue, job, &output, queued)
				} else if queued != nil {
					res, err = queue.runQueued(ctx, job, &output, queued)
				} else {
					res, err = t.backend.Run(ctx, job, &output)
				}
			} else if queued != nil {
				close(queued)
			}
			if err == nil {
				t.forgive(c, &res)
			}
			verdict := ""
			if err == nil && !res.Passed && t.base != "" {
				mu.Lock()
				fmt.Fprintf(t.out, "        %s failed again, so it runs without your change too, on %s\n", c.name, short(t.base))
				mu.Unlock()
				var same, blamed bool
				same, blamed, verdict = t.failsWithout(ctx, c, res.Tests)
				if err = ctx.Err(); err == nil && blamed && res.Late == 0 {
					mu.Lock()
					fmt.Fprintf(t.out, "        %s\n        in case it fails at random, %s runs up to %d more times with your change\n", verdict, c.name, mostTries-2)
					mu.Unlock()
					res, verdict, err = t.failsAgain(ctx, c, job, res)
				}
				mu.Lock()
				if same {
					before = append(before, c.name)
				}
				mu.Unlock()
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil && cut[i] && whole.Err() == nil {
				stopped = append(stopped, c.name)
				logger.Info("Stopped after another check failed", "event", "check.canceled", "failed_checks", names(failed),
					linef("  stop  %-12s because %s failed", c.name, strings.Join(names(failed), ", ")))
				note(i, func(s *CheckStatus) { s.State, s.Started = CheckStateWaiting, nil })
				return
			}
			if err != nil {
				// The error is returned, so people read about it there.
				if errors.Is(err, context.Canceled) {
					logger.Info("Check canceled", "event", "check.canceled")
				} else {
					logger.Error("Could not run check", "event", "check.error", "error", err)
				}
				if u := untold(err); u != nil {
					errs = append(errs, u) // which has the name
					if t.persist {
						fmt.Fprintf(t.out, "  none  %-12s couldn't tell\n%s", c.name, output.Bytes())
					}
				} else {
					errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
				}
				note(i, func(s *CheckStatus) { s.State, s.Started = CheckStateWaiting, nil })
				return
			}
			if res.Late > 0 {
				c.late = res.Late
				fmt.Fprintf(&output, "%s\n", c.cutOff())
			}
			state := CheckStatePassed
			if !res.Passed {
				c.tests, c.took = res.Tests, res.Run
				state, failed = CheckStateFailed, append(failed, c)
				twice = twice && res.Twice
				hurry()
			}
			note(i, func(s *CheckStatus) {
				s.State, s.Seconds, s.Tests, s.Muted = state, res.Run.Seconds(), testNames(c.tests.failed()), mutedList(res.Muted)
			})
			if res.Tests != nil && res.Tests.Trouble != "" {
				fmt.Fprintf(t.out, "        %s: %s\n", c.name, res.Tests.Trouble)
			}
			if res.Passed {
				output.Reset() // only failures are worth reading
			}
			logCheckResult(logger, c.name, res)
			for _, note := range []string{c.note, res.Note} {
				if note != "" {
					fmt.Fprintf(t.out, "        %s\n", note)
				}
			}
			if verdict != "" {
				fmt.Fprintf(t.out, "        %s\n", verdict)
			} else if doubted && !res.Passed {
				fmt.Fprintf(t.out, "        it failed again from nothing\n")
			} else {
				t.out.Write(output.Bytes())
			}
			if failed := c.tests.failed(); len(failed) > 0 {
				fmt.Fprintf(t.out, "        %d of %d tests failed: %s\n", len(failed), len(c.tests.Results), listed(testNames(failed), len(failed)))
			}
			if !res.Passed && t.onFailure != nil {
				t.onFailure(c.name, true)
			}
			if !res.Passed {
				t.saw(c, commit, res, failures{})
				said := failureOf(c.tests, output.String())
				fmt.Fprintf(&printed, "%s:\n%s\n", c.name, said)
				t.history.recordFailure(c, said)
				if t.persist {
					if err := t.repo.remember(failedNote + string(c.key)); err != nil {
						fmt.Fprintf(t.out, "        couldn't note that it failed: %v\n", err)
					}
				}
				return
			}
			if res.First != "" {
				first := c
				first.tests, first.took = res.Before, res.Run/2 // which is both runs together
				t.history.recordFailure(first, failureOf(res.Before, res.First))
			}
			if distrusted {
				t.live.trust(c)
			}
			before := t.history.failed[c.key]
			t.saw(c, commit, res, before)
			if before.count > 0 {
				t.live.flaked(t.flake(c, commit, before))
			}
			if c.second && c.keep && !t.clean {
				if t.stale == nil {
					t.stale = map[string]bool{}
				}
				t.stale[c.name] = true
			}
			t.history.recordPass(c.key, pastPass{res.Run, res.on, res.Muted})
			t.history.sawWork(c.name, time.Now())
			trailers[i] = t.history.trailer(c)
			if t.persist {
				if err := t.repo.remember(trailers[i]); err != nil {
					fmt.Fprintf(t.out, "        couldn't note that it passed: %v\n", err)
				}
			}
		})
		if queued != nil {
			<-queued
		}
	}
	wg.Wait()
	// What failed stays that way, whatever the checks say that couldn't tell.
	open := untold(errs...)
	if len(errs) > 0 && (open == nil || len(failed) == 0) {
		if open != nil {
			return nil, open
		}
		return nil, errors.Join(errs...)
	}
	if len(failed) > 0 {
		slices.Sort(stopped)
		return nil, &failure{failed, printed.String(), twice, stopped, before, open}
	}
	return trailers, nil
}
