package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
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
	persist   bool
	onFailure func(check string)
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
	)
	if note == nil {
		note = func(int, func(*CheckStatus)) {}
	}
	queue, _ := t.backend.(queuedBackend)
	order := make([]int, len(checks))
	for i := range order {
		order[i] = i
	}
	if queue != nil {
		// Keep progress and trailers in configuration order.
		slices.SortStableFunc(order, func(i, j int) int { return cmp.Compare(checks[j].typical, checks[i].typical) })
	}
	for _, i := range order {
		c := checks[i]
		// A pass is remembered so that retrying a refused push doesn't repeat it.
		mu.Lock()
		took, seen := t.passed[c.key]
		mu.Unlock()
		// Unless it turned out that this check can pass when it shouldn't.
		distrusted := t.doubts(c)
		if seen && !distrusted {
			note(i, func(s *CheckStatus) { s.State = CheckStatePassed })
			if c.evidence == "" {
				mu.Lock()
				trailers[i] = afterFailures(trailer(c.name, c.key, took), t.failed[c.key].count)
				mu.Unlock()
			}
			if t.persist {
				mu.Lock()
				fmt.Fprintf(t.out, "  skip  %-12s already passed here, in %s\n", c.name, round(took))
				mu.Unlock()
			}
			continue
		}
		if c.evidence != "" && !distrusted {
			mu.Lock()
			fmt.Fprintf(t.out, "  skip  %-12s already passed, evidence in %s\n", c.name, short(c.evidence))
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
			note(i, func(s *CheckStatus) { s.State, s.Started, s.Evidence = state, started, "" })
		}
		turn(!saysTurns(t.backend))
		// Wait only for submission, never for a result. Launch order alone
		// cannot ensure that the longest job reaches an idle worker first.
		var queued chan struct{}
		if queue != nil && c.typical > 0 {
			queued = make(chan struct{})
		}
		wg.Go(func() {
			var output bytes.Buffer
			job, err := t.job(c, commit)
			job.Turn = turn
			job.Keep, job.Once, job.Forget = c.keep && !t.clean && !distrusted, c.once, distrusted
			doubted := false
			if t.onFailure != nil {
				job.Doubt = func(output []byte, took time.Duration) {
					mu.Lock()
					defer mu.Unlock()
					doubted = true
					fmt.Fprintf(t.out, "  FAIL  %-12s run %s\n%s        making sure: running %s again without files kept from earlier runs\n",
						c.name, round(took), output, c.name)
					t.onFailure(c.name)
				}
			}
			var res Result
			if err == nil {
				if queued != nil {
					job.TypicalSeconds = c.typical
					res, err = queue.runQueued(ctx, job, &output, queued)
				} else {
					res, err = t.backend.Run(ctx, job, &output)
				}
			} else if queued != nil {
				close(queued)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
				note(i, func(s *CheckStatus) { s.State, s.Started = CheckStateWaiting, nil })
				return
			}
			word, state := "pass", CheckStatePassed
			if !res.Passed {
				word, state, failed = "FAIL", CheckStateFailed, append(failed, c)
				twice = twice && res.Twice
			}
			note(i, func(s *CheckStatus) { s.State, s.Seconds = state, res.Run.Seconds() })
			if res.Passed {
				output.Reset() // only failures are worth reading
			}
			fmt.Fprintf(t.out, "  %s  %-12s run %s, setup %s, queue %s\n",
				word, c.name, round(res.Run), round(res.Setup), round(res.Queue))
			for _, note := range []string{c.note, res.Note} {
				if note != "" {
					fmt.Fprintf(t.out, "        %s\n", note)
				}
			}
			if doubted && !res.Passed {
				fmt.Fprintf(t.out, "        it failed again from nothing, so files kept from earlier runs aren't why\n")
			} else {
				t.out.Write(output.Bytes())
			}
			if !res.Passed && t.onFailure != nil {
				t.onFailure(c.name)
			}
			if !res.Passed {
				fmt.Fprintf(&printed, "%s:\n%s\n", c.name, output.Bytes())
				t.hasFailed(c, output.String())
				if t.persist {
					if err := t.repo.remember(failedNote + c.key); err != nil {
						fmt.Fprintf(t.out, "        couldn't note that it failed: %v\n", err)
					}
				}
				return
			}
			if res.First != "" {
				t.hasFailed(c, res.First)
			}
			if distrusted {
				t.live.trust(c)
			}
			before := t.failed[c.key]
			if before.count > 0 {
				t.live.flaked(t.flake(c, commit, before))
			}
			if t.passed == nil {
				t.passed = map[string]time.Duration{}
			}
			t.passed[c.key] = res.Run
			trailers[i] = afterFailures(trailer(c.name, c.key, res.Run), before.count)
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
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(failed) > 0 {
		return nil, &failure{failed, printed.String(), twice}
	}
	return trailers, nil
}
