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
	// Random says which checks gave different answers for the same files. Those aren't in Failed.
	Random []string `json:"random,omitempty"`
	Log    string   `json:"output,omitempty"` // the end of what those printed
	Passed string   `json:"passed,omitempty"` // the last commit on which none failed
}

// checkClean starts a clean check of a stage's newest verified commit in the
// background, if there hasn't been one for a while and there is something new to
// check. The tag stays where it is whatever the answer, but a check that fails has to
// run from nothing after that, whether or not a commit brings evidence for it.
func (t *Trib) checkClean(ctx context.Context, p *plan) {
	if t.clean && !slices.ContainsFunc(p.checks, func(c plannedCheck) bool { return len(c.Files) > 0 }) {
		return // that is all it does anyway
	}
	if t.schedule.interval <= 0 || p.target == "" || p.pending > 0 || p.stage.Environment != "" {
		return
	}
	last := t.live.lastClean()
	ctx, finish, ok := t.schedule.start(ctx, time.Now(), last, p.target)
	if !ok {
		return
	}
	fmt.Fprintf(t.out, "%s: checking %s again from nothing\n", p.stage.Name, short(p.target))
	backend := apart(t.backend)
	side := t.independentChecks(backend)
	t.searches.wg.Go(func() {
		defer finish()
		result := CleanCheck{Commit: p.target, Passed: last.Passed}
		lacking := map[string]string{} // checks that need files they don't declare, with what they ask
		var wrong []Disproof
		timing := Timing{Commit: p.target, By: "clean"}
		// One at a time, to leave room for whatever arrives in the meantime.
		for _, c := range p.checks {
			job := c.jobFor(p.target)
			job.Aside, job.Muted = true, t.mutedOf(c)
			var output bytes.Buffer
			var res Result
			var err error
			if job.Command, err = t.commandWith(ctx, c, p.target); err == nil {
				res, err = t.runForgiving(ctx, backend, c, job, &output)
			}
			// Or it may just fail at random. If it was seen to do that on these very files, then
			// failing twice says nothing new.
			var n tries
			var past checkHistory
			known, random := t.live.seenRandom(c), false
			if err == nil {
				n.add(res.Passed, res.Tests)
			}
			for err == nil && n.again(res) && (n.runs < 2 || !known) {
				t.saw(c, p.target, res, past.failed[c.key])
				was := c
				was.tests, was.took = res.Tests, res.Run
				past.recordFailure(was, failureOf(res.Tests, output.String()))
				output.Reset()
				if res, err = t.runForgiving(ctx, backend, c, job, &output); err == nil {
					n.add(res.Passed, res.Tests)
				}
			}
			before := past.failed[c.key]
			if err == nil && n.failed > 0 && (n.random() || known) {
				random = true
				if res.Passed {
					flake := t.flake(c, p.target, before)
					flake.By = "clean"
					t.live.flaked(flake)
				}
				tests := before.tests
				if len(tests) == 0 {
					tests = testNames(res.Tests.failed())
				}
				said := fmt.Sprintf("%s fails at random: it %s from nothing", withNames(c.name, tests, len(tests)), &n)
				if known && n.failed == n.runs {
					said += ", but passed on the same files before"
				}
				result.Random = append(result.Random, said)
			}
			var answer string
			if err == nil && !res.Passed && !random {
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
			t.saw(c, p.target, res, before)
			state := CheckStatePassed
			if !res.Passed {
				state = "failed"
			}
			if !res.Passed && !random {
				result.Failed = append(result.Failed, c.name)
				wrong = append(wrong, Disproof{Check: c.name, Key: c.key, Commit: p.target, Time: time.Now()})
				if answer != "" {
					result.Broke = append(result.Broke, c.name+": "+answer)
				}
				result.Log += fmt.Sprintf("%s:\n%s\n", c.name, failureOf(res.Tests, output.String()))
			}
			timing.Checks = append(timing.Checks, CheckTime{c.name, state, res.Run.Seconds()})
		}
		result.Time, timing.Time = time.Now(), time.Now()
		result.Log = tail(result.Log)
		if len(result.Failed) == 0 && !slices.ContainsFunc(timing.Checks, func(c CheckTime) bool { return c.State != CheckStatePassed }) {
			result.Passed = p.target
		}
		t.live.cleaned(result, timing, lacking, wrong)
		fmt.Fprintf(t.out, "%s\n", result)
		for _, line := range result.Broke {
			fmt.Fprintf(t.out, "  %s\n", line)
		}
		for name := range lacking {
			fmt.Fprintf(t.out, "  %s\n", ShortCheckWarning(name))
		}
		fmt.Fprint(t.out, result.Log)
	})
}

func (t *Trib) giveWay() {
	if t.schedule.yield(time.Now()) {
		fmt.Fprintln(t.out, "the check from nothing has to wait for this")
	}
}

// explain looks into a check that fails from nothing with all files, on a commit that
// had passed it. It says whether that is because the check declares less than it needs,
// and what broke it since a commit on which it did pass, if there is one.
func (t *Trib) explain(ctx context.Context, c plannedCheck, passed, target string) (lacks bool, answer string, err error) {
	if len(c.Files) > 0 && !c.all {
		job, err := t.job(ctx, c, target)
		if err != nil {
			return false, "", err
		}
		job.Aside = true
		res, err := t.runForgiving(ctx, t.backend, c, job, io.Discard)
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
	answer, _, _, err = t.blameOne(ctx, strings.Fields(out), c, nil, 2)
	return lacks, answer, err
}

// ShortCheckWarning explains why a check now sees every file.
func ShortCheckWarning(check string) string {
	return check + " needs files that it doesn't declare, so it gets all of them until its files or what to ignore in " + config.File + " change"
}

func (c CleanCheck) String() string {
	if len(c.Failed) > 0 {
		return fmt.Sprintf("%s passed at %s, but not when run from nothing with all files", strings.Join(c.Failed, ", "), short(c.Commit))
	}
	if len(c.Random) > 0 {
		return fmt.Sprintf("%s was checked from nothing. %s", short(c.Commit), strings.Join(c.Random, ". "))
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

func (r *reporter) cleaned(c CleanCheck, timing Timing, short map[string]string, wrong []Disproof) {
	r.update(func(rep *Report) {
		rep.Clean = &c
		rep.Disproved = disproving(rep.Disproved, wrong)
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

// trust takes that back, now that the check has passed from nothing. What was disproved on
// other files stays that way.
func (r *reporter) trust(check plannedCheck) {
	r.update(func(rep *Report) {
		rep.Disproved = slices.DeleteFunc(slices.Clone(rep.Disproved), func(d Disproof) bool { return d.Key == check.key })
		if rep.Clean == nil {
			return
		}
		c := *rep.Clean
		c.Failed = slices.DeleteFunc(slices.Clone(c.Failed), func(name string) bool { return name == check.name })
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
