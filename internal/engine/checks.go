package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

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
	for i, c := range checks {
		// A pass is remembered so that retrying a refused push doesn't repeat it.
		mu.Lock()
		took, seen := t.passed[c.key]
		mu.Unlock()
		// Unless it turned out that this check can pass when it shouldn't.
		distrusted := t.live.distrusts(c.name)
		if seen && !distrusted {
			note(i, func(s *CheckStatus) { s.State = "passed" })
			if c.evidence == "" {
				trailers[i] = trailer(c.name, c.key, took)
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
			state, started := "waiting", (*time.Time)(nil)
			if running {
				now := time.Now()
				state, started = "running", &now
			}
			note(i, func(s *CheckStatus) { s.State, s.Started, s.Evidence = state, started, "" })
		}
		turn(!saysTurns(t.backend))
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
				res, err = t.backend.Run(ctx, job, &output)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
				note(i, func(s *CheckStatus) { s.State, s.Started = "waiting", nil })
				return
			}
			word, state := "pass", "passed"
			if !res.Passed {
				word, state, failed = "FAIL", "failed", append(failed, c)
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
				return
			}
			if distrusted {
				t.live.trust(c.name)
			}
			if t.passed == nil {
				t.passed = map[string]time.Duration{}
			}
			t.passed[c.key] = res.Run
			trailers[i] = trailer(c.name, c.key, res.Run)
			if t.persist {
				if err := t.repo.remember(trailers[i]); err != nil {
					fmt.Fprintf(t.out, "        couldn't note that it passed: %v\n", err)
				}
			}
		})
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
