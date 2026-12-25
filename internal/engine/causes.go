package engine

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// CauseKind identifies a cause. Readers may encounter new ones.
type CauseKind string

const (
	CauseWatcher  CauseKind = "watcher"  // trib watch is silent, or can't land anything
	CauseRetrying CauseKind = "retrying" // it tries the same work over and over
	CauseStopped  CauseKind = "stopped"  // it waits, as the environment seems to be broken
	CauseWorkers  CauseKind = "workers"  // no worker takes the checks
	CauseBusy     CauseKind = "busy"     // checks wait for a worker that has room
	CauseTurn     CauseKind = "turn"     // work passed, but another run is landing
	CauseFailing  CauseKind = "failing"  // runs fail, so work is tried again
	CauseSmall    CauseKind = "small"    // little lands at once
	CauseSlow     CauseKind = "slow"     // checks take longer than usual
	CauseStage    CauseKind = "stage"    // what comes after landing fails, or waits
	CausePassed   CauseKind = "passed"   // it is over, and only still counts
	CauseLine     CauseKind = "line"     // work waits, and nothing else is known
)

// Cause is something that slows work down, and what somebody can do about it. All that says
// so in words takes it from here, so that the page and the commands give the same advice.
type Cause struct {
	Kind CauseKind `json:"kind"`
	What string    `json:"what"`           // a sentence with the figures
	Do   string    `json:"do,omitempty"`   // the next step, or that there is none
	Show string    `json:"show,omitempty"` // the view of the page that has more
}

const (
	slowerBy   = 1.25            // times as long as usual, before a check counts as slow
	slowerFor  = 5 * time.Second // and at least this much longer
	slowerPart = .2              // of the time to land, before a slower check explains that
	stageWait  = time.Minute     // a stage can wait for a worker before that is worth a word
	flakyFor   = 24 * time.Hour  // what a check did before is a hint for this long
)

// scene is what the causes are found in: the events, how things are now, and what is usual.
type scene struct {
	*flow
	*Snapshot
	usual map[string]time.Duration // how long each check takes
}

// causes returns what is behind a dial, what matters most first. For one that is well within
// its range there is nothing to explain.
func (c scene) causes(d Dial) (all []Cause) {
	if d.Value == nil || !d.Off && (d.Of > 0 || *d.Value*2 < d.Limit) {
		return nil
	}
	var find []func() *Cause
	switch d.Name {
	case DialLanding:
		find = []func() *Cause{c.watcher, c.retrying, c.stopped, c.workers, c.busy, c.turn, c.failing, c.slow(d), c.line}
	case DialWait:
		find = []func() *Cause{c.watcher, c.retrying, c.stopped, c.workers, c.over(d), c.busy, c.turn, c.failing, c.small, c.slow(d), c.line}
	case DialChecks:
		find = []func() *Cause{c.slow(d), c.busy}
	case DialFirst:
		find = []func() *Cause{c.failing}
	case DialReady:
		find = []func() *Cause{c.stageFailed, c.stageWaits, c.stageRuns}
	}
	for _, f := range find {
		found := f()
		if found == nil || found.Kind == CauseLine && len(all) > 0 {
			continue
		}
		all = append(all, *found)
		if found.Kind == CausePassed { // what is going on now isn't why
			break
		}
	}
	return all
}

func (c scene) worker() *Worker {
	if c.Queue == nil {
		return nil
	}
	return c.Queue.Worker
}

func (c scene) watcher() *Cause {
	switch w := c.worker(); {
	case w != nil && w.State == WorkerStateQuiet:
		return &Cause{Kind: CauseWatcher, What: fmt.Sprintf("trib watch hasn’t reported for %s.", inWords(c.Taken.Sub(w.Updated))),
			Do: "Look whether it still runs, and start it again."}
	case c.Queue != nil && c.Queue.Error != "":
		return &Cause{Kind: CauseWatcher, What: fmt.Sprintf("trib watch can’t land anything. It says “%s”.", c.Queue.Error),
			Do: "Once that is solved, it goes on by itself."}
	}
	return nil
}

func (c scene) retrying() *Cause {
	stuck, why, since := 0, "", c.Taken.Add(-c.quiet(c.Taken))
	for _, e := range c.stuck {
		if !e.Time.Before(since) && !e.Time.After(c.Taken) {
			stuck, why = stuck+1, e.Why
		}
	}
	if stuck < 2 {
		return nil
	}
	return &Cause{Kind: CauseRetrying, What: fmt.Sprintf("trib keeps trying the same work and stops each time, %d times so far. It says “%s”.", stuck, why),
		Do: "Look for that message in the log of trib watch. If it isn’t about the work, starting trib watch again can help.", Show: "checking"}
}

func (c scene) stopped() *Cause {
	if c.Queue == nil || c.Queue.Stopped == nil {
		return nil
	}
	return &Cause{Kind: CauseStopped, What: fmt.Sprintf("Nothing lands for now, because %s fails on a commit that passed before.", strings.Join(c.Queue.Stopped.Checks, ", ")),
		Do: "That is rarely the work. Look at what the check needs from its surroundings, such as the network or a service. trib tries again by itself.", Show: "main"}
}

// room is how much of a kind the workers can run at once, and how much more of it they could
// run now. Other kinds take room as well.
func room(pool *PoolStatus, kind string) (places, free int) {
	for _, w := range pool.Workers {
		n, named := w.Take[kind]
		if !named {
			n, named = w.Take["other"]
		}
		if !named && len(w.Take) == 0 {
			n = w.Most
		}
		left := n - w.Running[kind]
		if w.Most > 0 {
			busy := 0
			for _, of := range w.Running {
				busy += of
			}
			n, left = min(n, w.Most), min(left, w.Most-busy)
		}
		places, free = places+n, free+max(0, left)
	}
	return places, free
}

func (c scene) landingStage() string {
	if len(c.Stages) == 0 {
		return ""
	}
	return c.Stages[0].Name
}

func (c scene) workers() *Cause {
	w, stage := c.worker(), c.landingStage()
	if w == nil || w.Pool == nil || w.Pool.Waiting[stage] == 0 {
		return nil
	}
	n := w.Pool.Waiting[stage]
	if len(w.Pool.Workers) == 0 {
		return &Cause{Kind: CauseWorkers, What: fmt.Sprintf("No worker is connected, and %s for one.", checksWait(n)),
			Do: "Look whether the workers still run and can reach trib watch.", Show: "checking"}
	}
	if places, _ := room(w.Pool, stage); places == 0 {
		return &Cause{Kind: CauseWorkers, What: fmt.Sprintf("No worker takes the checks of %s, and %s for one.", stage, checksWait(n)),
			Do: "Start one that does, or change what the others take with -take.", Show: "checking"}
	}
	return nil
}

func checksWait(n int) string {
	if n == 1 {
		return "1 check waits"
	}
	return fmt.Sprintf("%d checks wait", n)
}

func (c scene) busy() *Cause {
	w, stage := c.worker(), c.landingStage()
	if w == nil || w.Pool == nil || w.Pool.Waiting[stage] == 0 {
		return nil
	}
	places, free := room(w.Pool, stage)
	if places == 0 || free > 0 {
		return nil
	}
	runs := map[string]bool{}
	for _, q := range c.Queue.Requests {
		if q.State == QueueStateChecking && q.Run != "" {
			runs[q.Run] = true
		}
	}
	waiting, all, workers := w.Pool.Waiting[stage], 0, plural(len(w.Pool.Workers), "worker")
	for _, n := range w.Pool.Waiting { // of any stage, as the page counts them
		all += n
	}
	what := fmt.Sprintf("All workers are busy: %s for one of the %s on %s.", checksWait(all), plural(places, "place"), workers)
	often := "If this happens often, add a worker."
	if len(runs) > 1 {
		what = fmt.Sprintf("%d runs are being checked side by side, but %s only for %s at once. So %s.", len(runs), hasRoom(len(w.Pool.Workers)), plural(places, "check"), checksWait(all))
		often = "If this happens often, add a worker, or have trib watch try fewer groups at once with -groups."
	}
	do := often
	if left := c.left(w.Pool, stage, waiting, places); left > 0 {
		do = fmt.Sprintf("If nothing more is handed over, these are through in about %s. %s", inWords(left), often)
	}
	return &Cause{Kind: CauseBusy, What: what, Do: do, Show: "checking"}
}

// turn is about work that passed in a run of its own. Only one run lands at a time, so it
// waits for that and is then checked once more, together with what else passed.
func (c scene) turn() *Cause {
	if c.Queue == nil || len(c.Stages) == 0 {
		return nil
	}
	done, landing := 0, Request{}
	for _, q := range c.Queue.Requests {
		switch {
		case q.State != QueueStateChecking || q.Run == "":
		case q.Among == 0: // it isn't beside what lands, but in that
			landing = q
		case !slices.ContainsFunc(c.Stages[0].Checks, func(s CheckStatus) bool { return !c.through[q.Run][s.Name] }):
			done++
		}
	}
	if done == 0 || landing.Run == "" {
		return nil
	}
	have := "1 piece of work has passed its checks and waits"
	if done > 1 {
		have = fmt.Sprintf("%d pieces of work have passed their checks and wait", done)
	}
	do := "Nothing to do now: what passed goes next, all together."
	if c.busy() == nil { // or that says it
		do += " If this happens often, have trib watch try fewer groups at once with -groups, so that the run that lands gets the workers."
	}
	return &Cause{Kind: CauseTurn, What: fmt.Sprintf("%s for the run that is landing now, which has taken %s so far. Only one lands at a time.", have, inWords(c.Taken.Sub(landing.Since))),
		Do: do, Show: "checking"}
}

func hasRoom(workers int) string {
	if workers == 1 {
		return "the worker has room"
	}
	return fmt.Sprintf("the %d workers have room", workers)
}

// left is how long the workers need for what runs and waits, by how long that usually takes.
// It is 0 if that isn't known.
func (c scene) left(pool *PoolStatus, stage string, waiting, places int) time.Duration {
	var all time.Duration
	named := 0
	for _, j := range pool.Next {
		if string(j.Kind) != stage {
			continue
		}
		usual := c.usual[string(j.Check)]
		if usual == 0 {
			return 0
		}
		all, named = all+usual, named+1
	}
	if named == 0 {
		return 0
	}
	all = all * time.Duration(waiting) / time.Duration(named) // not all of many are named
	for _, w := range pool.Workers {
		for _, j := range w.Jobs {
			if string(j.Kind) == stage {
				all += max(0, c.usual[string(j.Check)]-c.Taken.Sub(j.Since))
			}
		}
	}
	return max(time.Minute, (all / time.Duration(places)).Round(time.Minute))
}

// failing is about the last hour, and names the check that failed most.
func (c scene) failing() *Cause {
	runs := c.lastRuns(c.Taken)
	failed, times, bad, last := "", map[string]int{}, 0, ""
	for _, r := range runs {
		if r.landed > 0 {
			continue
		}
		bad++
		for _, check := range r.failed {
			times[check]++
			if n := times[check]; n > times[failed] || n == times[failed] && check < failed {
				failed = check
			}
		}
	}
	if bad < 2 || failed == "" {
		return nil
	}
	for _, r := range runs {
		if slices.Contains(r.failed, failed) {
			last = r.run
		}
	}
	found := &Cause{Kind: CauseFailing, What: fmt.Sprintf("%d of the last %d runs failed, so their work was tried again. %s failed in %d of them.", bad, len(runs), failed, times[failed]),
		Do: fmt.Sprintf("Look at what %s printed. If it says the same for different work, the cause is on the branch or on the workers.", failed)}
	if last != "" {
		found.Show = "run " + last
	}
	if len(c.Stages) == 0 {
		return found
	}
	flaky := 0
	for _, f := range c.Stages[0].Flaky {
		if f.Check == failed && c.Taken.Sub(f.Time) < flakyFor {
			flaky++
		}
	}
	if flaky > 0 {
		found.Do = fmt.Sprintf("In the last day %s also failed and then passed on the same files, %s. Make it reliable first, because each such failure costs a whole run.", failed, plural(flaky, "time"))
	}
	return found
}

func (c scene) small() *Cause {
	var small, most int
	runs := c.lastRuns(c.Taken)
	for _, r := range slices.Backward(runs) {
		if r.landed == 0 || r.landed > 3 {
			break
		}
		small, most = small+1, max(most, r.landed)
	}
	if small < 3 {
		return nil
	}
	waited := 0 // when those began or before, as what came later couldn't be in them
	for _, r := range runs[len(runs)-small:] {
		waited = max(waited, len(c.waiting(r.at.Add(-time.Second))))
	}
	if waited <= 2*most {
		return nil
	}
	each := "one piece"
	if most > 1 {
		each = fmt.Sprintf("at most %d pieces", most)
	}
	return &Cause{Kind: CauseSmall, What: fmt.Sprintf("The last %d runs landed %s each, while up to %d waited.", small, each, waited),
		Do: "trib tries less at once after a failure, and more again as work passes. Work that conflicts with other work in line can’t land with it either.", Show: "line"}
}

// slow tells a check that got slower from workers that did.
func (c scene) slow(d Dial) func() *Cause {
	return func() *Cause {
		type slower struct {
			name      string
			is, usual time.Duration
		}
		var all []slower
		measured := 0
		for name, usual := range c.usual {
			took := within(c.slowest[name], c.Taken)
			if len(took) == 0 || usual < slowerFor {
				continue
			}
			measured++
			if is := median(took); float64(is) > slowerBy*float64(usual) && is-usual > slowerFor {
				all = append(all, slower{name, is, usual})
			}
		}
		if len(all) == 0 {
			return nil
		}
		slices.SortFunc(all, func(a, b slower) int {
			return cmp.Or(cmp.Compare(b.is-b.usual, a.is-a.usual), strings.Compare(a.name, b.name))
		})
		worst := all[0]
		if d.Name != DialChecks && (worst.is-worst.usual).Seconds() < slowerPart**d.Value {
			return nil // it is slower, but that isn't what takes so long
		}
		if len(all) >= 3 && 2*len(all) > measured {
			return &Cause{Kind: CauseSlow, What: fmt.Sprintf("%d of %d checks take longer than usual, %s most: %s instead of %s.", len(all), measured, worst.name, inWords(worst.is), inWords(worst.usual)),
				Do: "When most get slower at once, it is rarely the checks. Look at what else runs on the workers. Fewer checks at once on each, or a faster machine, would help."}
		}
		do := fmt.Sprintf("Most others take as long as ever, so look at what changed in %s lately.", worst.name)
		if c.busy() != nil {
			do = fmt.Sprintf("The workers are full now, and checks that run beside each other slow each other down. If %s stays slow after that, look at what changed in it.", worst.name)
		}
		return &Cause{Kind: CauseSlow, What: fmt.Sprintf("%s takes %s, and usually %s.", worst.name, inWords(worst.is), inWords(worst.usual)), Do: do}
	}
}

// over is for when only what landed before took so long.
func (c scene) over(d Dial) func() *Cause {
	return func() *Cause {
		waiting := c.waiting(c.Taken)
		if !d.Off || median(waiting).Seconds() > d.Limit {
			return nil
		}
		now := "Nothing is in line now."
		if n := len(waiting); n > 0 {
			now = fmt.Sprintf("What is in line now has waited %s at most.", inWords(waiting[0]))
		}
		return &Cause{Kind: CausePassed, What: "Work that landed in the last hour took this long. " + now,
			Do: "Nothing to do now. This goes back to normal once faster landings outnumber those. Below is where their time went."}
	}
}

func (c scene) line() *Cause {
	waiting := c.waiting(c.Taken)
	if len(waiting) == 0 {
		return nil
	}
	return &Cause{Kind: CauseLine, What: fmt.Sprintf("%s of work in line, the longest for %s.", plural(len(waiting), "piece"), inWords(waiting[0])),
		Do: "Look at what the first of them waits for.", Show: "checking"}
}

func (c scene) stageFailed() *Cause {
	since := c.Taken.Add(-c.unready(c.Taken))
	stage, times := "", 0
	for _, e := range c.broke {
		if e.Time.Before(since) || e.Time.After(c.Taken) {
			continue
		}
		if e.Stage != stage {
			stage, times = e.Stage, 0
		}
		times++
	}
	if times == 0 {
		return nil
	}
	what := stage + " failed."
	if times > 1 {
		what = fmt.Sprintf("%s failed %d times.", stage, times)
	}
	return &Cause{Kind: CauseStage, What: what, Do: "Look at what it printed, below. Mend that on the branch, or take out the change that broke it.", Show: "stage " + stage}
}

func (c scene) stageWaits() *Cause {
	w := c.worker()
	if w == nil || w.Pool == nil || len(c.Stages) == 0 {
		return nil
	}
	for _, j := range w.Pool.Next {
		waited := c.Taken.Sub(j.Since)
		if string(j.Kind) == c.Stages[0].Name || j.Aside || waited < stageWait || !slices.ContainsFunc(c.Stages, func(s StageSnapshot) bool { return s.Name == string(j.Kind) }) {
			continue
		}
		return &Cause{Kind: CauseStage, What: fmt.Sprintf("%s has waited %s for a worker, because the checks of work that is landing go first.", j.Kind, inWords(waited)),
			Do: fmt.Sprintf("It starts once landing leaves a worker free. If this happens often, add a worker that only takes %s, with -take %s=1.", j.Kind, j.Kind), Show: "checking"}
	}
	return nil
}

func (c scene) stageRuns() *Cause {
	if len(c.Stages) < 2 {
		return nil
	}
	for _, s := range c.Stages[1:] {
		for _, check := range s.Checks {
			if s.State != StageStateChecking || check.State != CheckStateRunning || check.Started == nil {
				continue
			}
			usually := ""
			if d := typicalDuration(check.Name, s.Timings); d > 0 {
				usually = fmt.Sprintf(", and usually takes %s", inWords(time.Duration(d*float64(time.Second))))
			}
			return &Cause{Kind: CauseStage, What: fmt.Sprintf("%s is being checked. It has run for %s%s.", s.Name, inWords(c.Taken.Sub(*check.Started)), usually),
				Do: "Nothing to do now: a newer version is ready once it passes.", Show: "stage " + s.Name}
		}
	}
	return nil
}

// inWords is a time as the page writes it, only as exact as somebody needs.
func inWords(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 600 && s%60 > 0:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	case s < 36000 && s/60%60 > 0:
		return fmt.Sprintf("%dh %dm", s/3600, s/60%60)
	}
	return fmt.Sprintf("%dh", s/3600)
}
