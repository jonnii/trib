package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/config"
)

// CleanCheck is what came of running a stage's checks from nothing on a commit that
// had already passed. It catches passes that were only thanks to files kept from
// earlier runs, on this machine or on one that supplied evidence. Checks get all files
// for it, so it also catches those that need more than they declare.
type CleanCheck struct {
	Commit string    `json:"commit"`
	Time   time.Time `json:"time"`
	Failed []string  `json:"failed,omitempty"` // until they pass from nothing on a newer commit
	Broke  []string  `json:"broke,omitempty"`  // what the search for the cause of that found
	Log    string    `json:"output,omitempty"` // the end of what those printed
	Passed string    `json:"passed,omitempty"` // the last commit on which none failed
}

// checkClean starts a clean check of a stage's newest verified commit in the
// background, if there hasn't been one for a while and there is something new to
// check. The tag stays where it is whatever the answer, but a check that fails has to
// run from nothing after that, whether or not a commit brings evidence for it.
func (t *Trib) checkClean(ctx context.Context, p *plan) {
	if t.clean && !slices.ContainsFunc(p.checks, func(c plannedCheck) bool { return len(c.Files) > 0 }) {
		return // that is all it does anyway
	}
	if t.cleanEvery <= 0 || p.target == "" || p.pending > 0 || p.stage.Environment != "" {
		return
	}
	last := t.live.lastClean()
	if last.Commit == p.target || time.Since(last.Time) < t.cleanEvery || time.Since(t.cleanTried) < min(t.cleanEvery, maxRetry) {
		return
	}
	if !t.cleaning.CompareAndSwap(false, true) {
		return
	}
	t.cleanTried = time.Now()
	if last.Time.After(t.putOff) {
		t.putOff = time.Time{}
	}
	ctx, stop := context.WithCancel(ctx)
	t.cleanStop = stop
	fmt.Fprintf(t.out, "%s: checking %s again from nothing\n", p.stage.Name, short(p.target))
	backend := apart(t.backend)
	side := newTrib(t.repo, backend, t.out)
	side.live = t.live
	t.searches.wg.Go(func() {
		defer t.cleaning.Store(false)
		defer stop()
		result := CleanCheck{Commit: p.target, Passed: last.Passed}
		lacking := map[string]string{} // checks that need files they don't declare, with what they ask
		timing := Timing{Commit: p.target, By: "clean"}
		// One at a time, to leave room for whatever arrives in the meantime.
		for _, c := range p.checks {
			job := Job{Check: c.name, Command: c.Run, Commit: p.target, Env: c.Env, Kind: c.kind, Rank: c.rank, Aside: true}
			var output bytes.Buffer
			res, err := backend.Run(ctx, job, &output)
			if err == nil && !res.Passed {
				var again Result // or it may just be flaky
				if again, err = backend.Run(ctx, job, io.Discard); again.Passed {
					fmt.Fprintf(t.out, "  %s: flaky, %s failed and then passed\n", c.name, short(p.target))
					res = again
				}
			}
			var answer string
			if err == nil && !res.Passed {
				var lacks bool
				if lacks, answer, err = side.explain(ctx, c, last.Passed, p.target); lacks {
					lacking[c.name] = c.Asks()
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				fmt.Fprintf(t.out, "couldn't check %s from nothing: %s: %v\n", short(p.target), c.name, err)
				return
			}
			state := "passed"
			if !res.Passed {
				state = "failed"
				result.Failed = append(result.Failed, c.name)
				if answer != "" {
					result.Broke = append(result.Broke, c.name+": "+answer)
				}
				result.Log += fmt.Sprintf("%s:\n%s\n", c.name, output.Bytes())
			}
			timing.Checks = append(timing.Checks, CheckTime{c.name, state, res.Run.Seconds()})
		}
		result.Time, timing.Time = time.Now(), time.Now()
		result.Log = tail(result.Log)
		if len(result.Failed) == 0 {
			result.Passed = p.target
		}
		t.live.cleaned(result, timing, lacking)
		fmt.Fprintf(t.out, "%s\n", result)
		for _, line := range result.Broke {
			fmt.Fprintf(t.out, "  %s\n", line)
		}
		for name := range lacking {
			fmt.Fprintf(t.out, "  %s\n", sayShort(name))
		}
		fmt.Fprint(t.out, result.Log)
	})
}

// giveWay stops a clean check, since the machine has work that somebody waits for. It
// starts again when that is done. If it was put off for cleanEvery already, it goes on.
func (t *Trib) giveWay() {
	if t.cleanStop == nil || !t.cleaning.Load() {
		return
	}
	if t.putOff.IsZero() {
		t.putOff = time.Now()
	} else if time.Since(t.putOff) > t.cleanEvery {
		return
	}
	fmt.Fprintf(t.out, "the check from nothing has to wait for this\n")
	t.cleanStop()
	t.cleanStop, t.cleanTried = nil, time.Time{}
}

// explain looks into a check that fails from nothing with all files, on a commit that
// had passed it. It says whether that is because the check declares less than it needs,
// and what broke it since a commit on which it did pass, if there is one.
func (t *Trib) explain(ctx context.Context, c plannedCheck, passed, target string) (lacks bool, answer string, err error) {
	if len(c.Files) > 0 && !c.all {
		job, err := t.job(c, target)
		if err != nil {
			return false, "", err
		}
		job.Aside = true
		res, err := t.backend.Run(ctx, job, io.Discard)
		if err != nil {
			return false, "", err
		}
		lacks = job.Files != nil && res.Passed
	}
	if passed == "" {
		return lacks, "", nil
	}
	if on, err := t.repo.contains(target, passed); err != nil || !on {
		return lacks, "", err
	}
	out, err := t.repo.git("rev-list", "--first-parent", "--reverse", passed+".."+target)
	if err != nil || out == "" {
		return lacks, "", err
	}
	c.all = true
	answer, _, _, err = t.blameOne(ctx, strings.Fields(out), c, nil)
	return lacks, answer, err
}

func sayShort(check string) string {
	return check + " needs files that it doesn't declare, so it gets all of them until its files or what to ignore in " + config.File + " change"
}

func (c CleanCheck) String() string {
	if len(c.Failed) > 0 {
		return fmt.Sprintf("%s passed at %s, but not when run from nothing with all files", strings.Join(c.Failed, ", "), short(c.Commit))
	}
	return fmt.Sprintf("%s also passed from nothing", short(c.Commit))
}

func (r *reporter) lastClean() CleanCheck {
	if r == nil {
		return CleanCheck{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.report.Clean == nil {
		return CleanCheck{}
	}
	return *r.report.Clean
}

func (r *reporter) cleaned(c CleanCheck, timing Timing, short map[string]string) {
	r.update(func(rep *Report) {
		rep.Clean = &c
		all := maps.Clone(rep.Short) // the old one may be on its way out
		if all == nil {
			all = map[string]string{}
		}
		maps.Copy(all, short)
		rep.Short = all
		rep.Timings = newest(append([]Timing{timing}, rep.Timings...))
	})
}

// distrusts says whether a check failed when it last ran from nothing, though it had
// passed.
func (r *reporter) distrusts(check string) bool {
	return slices.Contains(r.lastClean().Failed, check)
}

// trust takes that back, now that the check has passed from nothing.
func (r *reporter) trust(check string) {
	r.update(func(rep *Report) {
		c := *rep.Clean
		c.Failed = slices.DeleteFunc(slices.Clone(c.Failed), func(name string) bool { return name == check })
		if len(c.Failed) == 0 {
			c.Log, c.Broke = "", nil
		}
		rep.Clean = &c
	})
}

// short says whether a check turned out to need files that it doesn't declare, and
// still declares the same.
func (r *reporter) short(name string, c Check) bool {
	if r == nil || len(c.Files) == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.report.Short[name] == c.Asks()
}
