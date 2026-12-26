package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"time"
)

// Bottlenecks says where the time goes that work takes to land, and what would make that
// shorter. It looks at the newest landing runs only, so it costs the same however busy a
// branch is. Everything about them is in the events. Times are in seconds.
type Bottlenecks struct {
	From time.Time `json:"from"` // when the first of these runs began
	To   time.Time `json:"to"`   // when the last one ended
	Runs int       `json:"runs"`
	// Ended counts these runs by what became of them: "landed", or the state of a RunEnded.
	Ended map[string]int `json:"ended"`
	// More says that there are older runs which were left out.
	More bool `json:"more,omitempty"`

	Assembly *Assembly     `json:"assembly,omitempty"`
	Landing  *LandingShare `json:"landing,omitempty"` // missing if nothing landed
	// Checking is about the runs that had to run checks, and passed. Reused is how many landed
	// work without running any, on evidence from before it was handed over.
	Checking *CheckingRuns `json:"checking,omitempty"`
	Reused   int           `json:"reused"`
	// Shorter has what would make those runs shorter, the most helpful first.
	Shorter []Shorter   `json:"shorter"`
	Checks  []CheckCost `json:"checks"` // of all stages, the most expensive first
	// Asked is what comes of the changes that somebody asked about.
	Asked *CheckingRuns `json:"asked,omitempty"`
}

// LandingShare is where the time of work went between its handover and its landing. The
// parts are means and add up to Mean.
type LandingShare struct {
	Changes int     `json:"changes"`
	Mean    float64 `json:"mean"`
	Usual   float64 `json:"usual"` // the median
	Slow    float64 `json:"slow"`  // one in ten took longer
	Checks  float64 `json:"checks"`
	Failed  float64 `json:"failed"`  // in runs with it that failed
	Stopped float64 `json:"stopped"` // in runs with it that were given up for another reason
	Held    float64 `json:"held"`    // it waited for a person, or for other work
	// Again is checks after they had passed beside the queue, because the branch had moved on.
	Again float64 `json:"again"`
	// Idle is time in which it had passed there, and trib was busy with something else.
	Idle float64 `json:"idle"`
	Line float64 `json:"line"` // the rest
}

// CheckingRuns is how long runs take, on average.
type CheckingRuns struct {
	Runs int     `json:"runs"`
	Mean float64 `json:"mean"` // until the last check's end
	// Longest is the longest check of each run. With enough places to run checks, a run would
	// take no longer than that.
	Longest float64 `json:"longest"`
}

// ShorterKind is a way to make runs shorter.
type ShorterKind string

const (
	// ShorterCheck is Check taking half as long.
	ShorterCheck ShorterKind = "check"
	// ShorterPlace is running one more check at the same time.
	ShorterPlace ShorterKind = "place"
	// ShorterReady is never waiting for a worker that has to start, or that other work keeps busy.
	ShorterReady ShorterKind = "ready"
	// ShorterAlone is checks taking as long as in the clean run, which has them one at a time.
	// If that is much, the machines are the limit: the checks slow each other down.
	ShorterAlone ShorterKind = "alone"
)

// Shorter is what one change by itself would take off the mean of the runs. It is the least,
// since the other checks take as long as they did. If they share a machine, they get faster too.
type Shorter struct {
	Kind    ShorterKind `json:"kind"`
	Check   string      `json:"check,omitempty"`
	Seconds float64     `json:"seconds"`
}

// CheckCost is what one check costs. What isn't known is zero.
type CheckCost struct {
	Stage  string  `json:"stage"`
	Check  string  `json:"check"`
	Ran    int     `json:"ran"`    // how often it ran to the end
	Failed int     `json:"failed"` // of those
	Flaky  int     `json:"flaky"`  // how often it passed after that on the same files
	Reused int     `json:"reused"` // runs that landed work without having to run it
	Total  float64 `json:"total"`  // the time of all of those that ran
	Usual  float64 `json:"usual"`  // the median of those that passed
	Slow   float64 `json:"slow"`   // one in ten took longer
	// Before and Since are the medians of the older and the newer half. They are only here if
	// they are far enough apart to mean something.
	Before float64 `json:"before,omitempty"`
	Since  float64 `json:"since,omitempty"`
	// Commit is the median of what ran before people and agents committed, and Clean of what
	// ran from nothing. Those are often other machines, or ones with less to do.
	Commit float64 `json:"commit,omitempty"`
	Clean  float64 `json:"clean,omitempty"`
}

// WhatIf is a question about checks that take another time than they do.
type WhatIf struct {
	Check string  // a pattern, as in path.Match
	Part  float64 // of the time that they take, if Takes is zero
	Takes time.Duration
}

// BottleneckOptions says what to look at.
type BottleneckOptions struct {
	Runs int       // at most this many
	From time.Time // no older ones, unless it is zero
	If   []WhatIf
}

// slotTolerance is how long after a check the next one in its place can begin.
const slotTolerance = 2 * time.Second

// checkJob is a check that ran in a run, by the time since the run's first event.
type checkJob struct {
	check       string
	begin, take time.Duration
}

// landingRun is what the events say about a Run.
type landingRun struct {
	id       string
	waits    []float64 // one per landed change, even when all checks were reused
	from, to time.Time
	checked  time.Time // when the last check ended
	state    string    // see Bottlenecks.Ended, or empty if it goes on
	work     []string  // branches
	commits  []string  // of those
	jobs     []checkJob
	skipped  []string
	proven   bool // a run beside the queue passed for it, so it had nothing left to check
}

func (r *landingRun) passed() bool { return r.state == runLanded || r.state == RunPassed }

// half says that the events which it began with are gone. Work that lands on evidence alone has
// no more than the event which says so.
func (r *landingRun) half() bool { return len(r.work) == 0 && len(r.jobs) > 0 }

// reused says whether it had evidence for a check from before.
func (r *landingRun) reused(check string) bool {
	return r.state == runLanded && !r.proven && (len(r.work) == 0 || slices.Contains(r.skipped, check))
}

const runLanded = "landed"

// Bottlenecks looks for them in the newest landing runs of a branch.
func (t *Reader) Bottlenecks(ctx context.Context, branch string, options BottleneckOptions) (*Bottlenecks, error) {
	head, shared, err := t.sync(ctx, branch)
	if err != nil {
		return nil, err
	}
	if !shared && !t.local {
		return nil, fmt.Errorf("there is no %s, and only what happens to a shared branch is written down", remoteName)
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	events, err := t.repo.assemblyEvents(branch)
	if err != nil {
		return nil, err
	}
	past, err := t.repo.past(head)
	if err != nil {
		return nil, err
	}
	_, elsewhere := collect(past)
	var flaky []Flake
	for _, stage := range config.Stages {
		rep, err := t.repo.report(stage.Name)
		if err != nil {
			return nil, err
		}
		elsewhere, flaky = append(elsewhere, rep.Timings...), append(flaky, rep.Flaky...)
	}
	return bottlenecksOf(events, config.Stages, elsewhere, flaky, options)
}

func bottlenecksOf(events []Event, stages []Stage, elsewhere []Timing, flaky []Flake, options BottleneckOptions) (*Bottlenecks, error) {
	runs, more := landingRuns(events, options)
	b := &Bottlenecks{Runs: len(runs), More: more, Ended: map[string]int{}, Shorter: []Shorter{}, Checks: []CheckCost{}}
	if len(runs) == 0 {
		return b, nil
	}
	assembly, err := measureAssembly(events, runs)
	if err != nil {
		return nil, err
	}
	b.Assembly = assembly
	b.From = runs[0].from
	var replays []replay
	for _, r := range runs {
		b.Ended[r.state]++
		if r.to.After(b.To) {
			b.To = r.to
		}
		if r.passed() && len(r.jobs) > 0 {
			replays = append(replays, newReplay(r.jobs))
		} else if r.state == runLanded && !r.proven {
			b.Reused++
		}
	}
	b.Landing = landingShare(events, runs, b.From, b.To)
	b.Checks = checkCosts(events, stages, runs, elsewhere, flaky, b.From, b.To)
	if len(replays) == 0 {
		return b, nil
	}
	b.Checking = checkingRuns(replays, sameTime)
	b.Shorter = shorter(replays, b.Checking.Mean, b.Checks)
	if len(options.If) > 0 {
		takes, err := asked(options.If, replays)
		if err != nil {
			return nil, err
		}
		b.Asked = checkingRuns(replays, takes)
	}
	return b, nil
}

// landingRuns returns the newest runs that are over, oldest first, and whether there are more.
func landingRuns(events []Event, options BottleneckOptions) (runs []*landingRun, more bool) {
	byID := map[string]*landingRun{}
	for _, e := range events {
		if e.Run == "" {
			continue
		}
		r := byID[e.Run]
		if r == nil {
			r = &landingRun{id: e.Run, from: e.Time}
			byID[e.Run], runs = r, append(runs, r)
		}
		switch e.Kind {
		case WorkChecking:
			r.work, r.commits = append(r.work, e.Branch), append(r.commits, e.Commit)
		case CheckPassed, CheckFailed:
			if took := inSeconds(e.Seconds); took > 0 {
				r.jobs = append(r.jobs, checkJob{e.Check, max(0, e.Time.Sub(r.from)-took), took})
				r.checked = e.Time
			}
		case CheckSkipped:
			r.skipped = append(r.skipped, e.Check)
		case WorkLanded:
			r.state, r.to = runLanded, e.Time
			r.waits = append(r.waits, e.Seconds)
		case RunEnded:
			r.state, r.to = e.State, e.Time
		}
	}
	passed := map[string]bool{} // commits
	for _, r := range runs {
		r.proven = slices.ContainsFunc(r.commits, func(c string) bool { return passed[c] })
		if r.state == RunPassed {
			for _, c := range r.commits {
				passed[c] = true
			}
		}
	}
	runs = slices.DeleteFunc(runs, func(r *landingRun) bool { return r.half() || r.state == "" || r.from.Before(options.From) })
	if extra := len(runs) - options.Runs; options.Runs > 0 && extra > 0 {
		runs, more = runs[extra:], true
	}
	return runs, more
}

func inSeconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// landingShare follows each piece of work that landed in these runs.
func landingShare(events []Event, runs []*landingRun, from, to time.Time) *LandingShare {
	during := map[string][]*landingRun{} // by the work in them
	for _, r := range runs {
		for _, branch := range r.work {
			during[branch] = append(during[branch], r)
		}
	}
	held := map[string][]span{}
	var paused []span // by a person, for all work
	hold := func(e Event, holds bool) {
		all := held[e.Branch]
		open := len(all) > 0 && all[len(all)-1].to.IsZero()
		if holds && !open {
			held[e.Branch] = append(all, span{from: e.Time})
		} else if !holds && open {
			all[len(all)-1].to = e.Time
		}
	}
	s := &LandingShare{}
	var waits []float64
	for _, e := range events {
		switch e.Kind {
		case QueuePaused:
			if e.State == pausedLanding {
				paused = append(paused, span{from: e.Time})
			}
		case QueueResumed:
			if n := len(paused); e.State == pausedLanding && n > 0 {
				paused[n-1].to = e.Time
			}
		case WorkHeld:
			// Work whose checks failed is only set aside for a moment.
			hold(e, len(e.Checks) == 0)
		case WorkReleased, WorkChecking, WorkReturned, WorkDropped, WorkGone, WorkHandedOver:
			hold(e, false)
		case WorkLanded:
			hold(e, false)
			handed := e.Time.Add(-inSeconds(e.Seconds))
			// Runs before the first of these are unknown, and would look like waiting in line.
			if e.Run == "" || handed.Before(from) || e.Time.After(to) {
				break
			}
			parts := split(handed, e.Time, during[e.Branch], slices.Concat(held[e.Branch], paused))
			s.Checks += parts[partChecks]
			s.Failed += parts[partFailed]
			s.Stopped += parts[partStopped]
			s.Held += parts[partHeld]
			s.Again += parts[partAgain]
			s.Idle += parts[partIdle]
			s.Line += parts[partLine]
			waits = append(waits, e.Seconds)
		}
	}
	if len(waits) == 0 {
		return nil
	}
	n := float64(len(waits))
	for _, part := range []*float64{&s.Checks, &s.Failed, &s.Stopped, &s.Held, &s.Again, &s.Idle, &s.Line} {
		*part /= n
		s.Mean += *part
	}
	s.Changes, s.Usual, s.Slow = len(waits), middle(waits), slowTenth(waits)
	return s
}

// The parts of a wait. Where two apply at once, such as when a run beside the queue fails
// during the one that lands the work, the first one counts.
const (
	partChecks = iota
	partAgain
	partFailed
	partStopped
	partHeld
	partIdle
	partLine
	partCount
)

func split(from, to time.Time, runs []*landingRun, held []span) (sum [partCount]float64) {
	type stretch struct {
		span
		part int
	}
	var all []stretch
	edges := []time.Time{from, to}
	add := func(s span, part int) {
		if s.from.Before(from) {
			s.from = from
		}
		if s.to.IsZero() || s.to.After(to) {
			s.to = to
		}
		if s.from.Before(s.to) {
			all, edges = append(all, stretch{s, part}), append(edges, s.from, s.to)
		}
	}
	for _, r := range runs {
		part, end := partStopped, r.to
		switch {
		case r.passed() && r.proven && len(r.jobs) > 0:
			part = partAgain
		case r.passed():
			part = partChecks
		case r.state == RunFailed || r.state == RunSplit:
			part = partFailed
		}
		if r.state == RunPassed && !r.checked.IsZero() {
			end = r.checked
			add(span{end, r.to}, partIdle)
		}
		add(span{r.from, end}, part)
	}
	for _, h := range held {
		add(h, partHeld)
	}
	slices.SortFunc(edges, time.Time.Compare)
	for i, begin := range edges[1:] {
		begin, end := edges[i], begin
		part := partLine
		for _, s := range all {
			if s.has(begin) {
				part = min(part, s.part)
			}
		}
		sum[part] += end.Sub(begin).Seconds()
	}
	return sum
}

// checkCosts adds up what ran in that time, for landing work or after that.
func checkCosts(events []Event, stages []Stage, runs []*landingRun, elsewhere []Timing, flaky []Flake, from, to time.Time) []CheckCost {
	during := func(t time.Time) bool { return !t.Before(from) && !t.After(to) }
	costs := []CheckCost{}
	for _, stage := range stages {
		for _, check := range stage.Checks {
			c := CheckCost{Stage: stage.Name, Check: check}
			var passed, commit, clean []float64
			for _, e := range events {
				if e.Check != check || e.Stage != stage.Name || e.Seconds <= 0 || !during(e.Time) || e.Kind != CheckPassed && e.Kind != CheckFailed {
					continue
				}
				c.Ran++
				c.Total += e.Seconds
				if e.Kind == CheckFailed {
					c.Failed++
				} else {
					passed = append(passed, e.Seconds)
				}
			}
			for _, r := range runs {
				if stage.Name == stages[0].Name && r.reused(check) {
					c.Reused++
				}
			}
			for _, f := range flaky {
				if f.Check == check && during(f.Time) {
					c.Flaky++
				}
			}
			for _, t := range elsewhere {
				for _, ran := range t.Checks {
					if ran.Name != check || ran.State != CheckStatePassed || !during(t.Time) {
						continue
					}
					switch t.By {
					case "commit":
						commit = append(commit, ran.Seconds)
					case "clean":
						clean = append(clean, ran.Seconds)
					}
				}
			}
			c.Before, c.Since = drift(passed)
			c.Usual, c.Slow, c.Commit, c.Clean = middle(passed), slowTenth(passed), middle(commit), middle(clean)
			costs = append(costs, c)
		}
	}
	slices.SortStableFunc(costs, func(a, b CheckCost) int { return cmp.Compare(b.Total, a.Total) })
	return costs
}

// drift compares the older half of some times with the newer one. It takes a clear difference
// in enough of them, as times vary a lot from one run to the next.
func drift(times []float64) (before, since float64) {
	const enough = 8
	half := len(times) / 2
	if half < enough {
		return 0, 0
	}
	before, since = middle(times[:half]), middle(times[len(times)-half:])
	if math.Abs(since-before) < max(2, min(before, since)/4) {
		return 0, 0
	}
	return before, since
}

func middle(times []float64) float64 {
	if len(times) == 0 {
		return 0
	}
	times = slices.Sorted(slices.Values(times))
	return (times[(len(times)-1)/2] + times[len(times)/2]) / 2
}

func slowTenth(times []float64) float64 {
	if len(times) == 0 {
		return 0
	}
	times = slices.Sorted(slices.Values(times))
	return times[(len(times)*9+9)/10-1]
}

// replay plays the checks of a run again, in the order that they began in. It knows the
// places that they ran in from when they did: a check either follows another one, or was in
// a place that opened then.
type replay struct {
	jobs  []checkJob      // by when they began
	opens []time.Duration // when each place did
	waits []time.Duration // what a job can't begin before, or zero if it only needs a place
}

func newReplay(jobs []checkJob) replay {
	r := replay{jobs: slices.Clone(jobs)}
	slices.SortStableFunc(r.jobs, func(a, b checkJob) int { return cmp.Compare(a.begin, b.begin) })
	var free []time.Duration
	for _, j := range r.jobs {
		place := -1
		for k, at := range free {
			if at <= j.begin+slotTolerance && (place < 0 || at > free[place]) {
				place = k
			}
		}
		wait := time.Duration(0)
		if place < 0 {
			free, r.opens = append(free, 0), append(r.opens, j.begin)
			place = len(free) - 1
		} else if j.begin-free[place] > slotTolerance {
			wait = j.begin // it waited for something else, such as a worker to start again
		}
		free[place] = j.begin + j.take
		r.waits = append(r.waits, wait)
	}
	return r
}

func sameTime(j checkJob) time.Duration { return j.take }

// play returns when the last check would end, and how long the longest one would take.
func (r replay) play(takes func(checkJob) time.Duration) (end, longest time.Duration) {
	free := slices.Clone(r.opens)
	for i, j := range r.jobs {
		place := 0
		for k := range free {
			if free[k] < free[place] {
				place = k
			}
		}
		took := takes(j)
		free[place] = max(free[place], r.waits[i]) + took
		end, longest = max(end, free[place]), max(longest, took)
	}
	return end, longest
}

func checkingRuns(replays []replay, takes func(checkJob) time.Duration) *CheckingRuns {
	c := &CheckingRuns{Runs: len(replays)}
	for _, r := range replays {
		end, longest := r.play(takes)
		c.Mean += end.Seconds() / float64(len(replays))
		c.Longest += longest.Seconds() / float64(len(replays))
	}
	return c
}

// shorter tries one change after another. Those that wouldn't help are left out.
func shorter(replays []replay, mean float64, costs []CheckCost) []Shorter {
	found := []Shorter{}
	add := func(kind ShorterKind, check string, change func(replay) replay, takes func(checkJob) time.Duration) {
		sum := 0.0
		for _, r := range replays {
			end, _ := change(r).play(takes)
			sum += end.Seconds()
		}
		if saves := mean - sum/float64(len(replays)); saves >= .5 {
			found = append(found, Shorter{kind, check, saves})
		}
	}
	same := func(r replay) replay { return r }
	checks, clean := map[string]bool{}, map[string]float64{}
	for _, r := range replays {
		for _, j := range r.jobs {
			checks[j.check] = true
		}
	}
	for _, c := range costs {
		if checks[c.Check] {
			clean[c.Check] = c.Clean
		}
	}
	for _, check := range slices.Sorted(maps.Keys(checks)) {
		add(ShorterCheck, check, same, func(j checkJob) time.Duration {
			if j.check == check {
				return j.take / 2
			}
			return j.take
		})
	}
	add(ShorterPlace, "", func(r replay) replay {
		r.opens = append(slices.Clone(r.opens), 0)
		return r
	}, sameTime)
	add(ShorterReady, "", func(r replay) replay {
		r.opens, r.waits = make([]time.Duration, len(r.opens)), make([]time.Duration, len(r.waits))
		return r
	}, sameTime)
	add(ShorterAlone, "", same, func(j checkJob) time.Duration {
		if alone := inSeconds(clean[j.check]); alone > 0 {
			return min(alone, j.take)
		}
		return j.take
	})
	slices.SortStableFunc(found, func(a, b Shorter) int { return cmp.Compare(b.Seconds, a.Seconds) })
	return found
}

// asked turns questions into the time that each check would take. The last that fits counts.
func asked(questions []WhatIf, replays []replay) (func(checkJob) time.Duration, error) {
	answers := map[string]WhatIf{}
	for _, q := range questions {
		fits := false
		for _, r := range replays {
			for _, j := range r.jobs {
				ok, err := path.Match(q.Check, j.check)
				if err != nil {
					return nil, fmt.Errorf("%q isn't a name or pattern: %w", q.Check, err)
				}
				if ok {
					fits, answers[j.check] = true, q
				}
			}
		}
		if !fits {
			return nil, errors.New("no check that ran to land work is called " + q.Check)
		}
	}
	return func(j checkJob) time.Duration {
		q, ok := answers[j.check]
		switch {
		case !ok:
			return j.take
		case q.Takes > 0:
			return q.Takes
		}
		return time.Duration(float64(j.take) * q.Part)
	}, nil
}
