package engine

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Dials say whether trib runs as it should. Each is one measure with a normal range. The
// measures follow from the events, and what is usual from the commits, which go back further.
// So whoever has the repository comes to the same answer.

// DialName identifies a measure. Readers may encounter new ones.
type DialName string

const (
	// DialLanding is how long nothing has landed or was handed back while work is in line.
	DialLanding DialName = "landing"
	// DialWait is how long work takes to land. It counts work still in line, or it would look
	// fine when nothing lands.
	DialWait DialName = "wait"
	// DialChecks is how long the checks of a landing run take, if any had to run.
	DialChecks DialName = "checks"
	// DialFirst is how many of the last landing runs landed their work.
	DialFirst DialName = "first"
	// DialReady is how long work has landed without a new version for people to promote.
	DialReady DialName = "ready"
)

// Dial is one measure. Times are in seconds.
type Dial struct {
	Name DialName `json:"name"`
	// Value is missing if there was nothing to measure lately.
	Value *float64 `json:"value,omitempty"`
	Of    int      `json:"of,omitempty"` // what Value is a part of, if it is a count
	// Limit is the end of the normal range: the most, or for a count the least. It is
	// missing until trib knows what is usual, or as long as there is nothing to count.
	Limit float64    `json:"limit,omitempty"`
	Set   bool       `json:"set,omitempty"`   // trib.yaml says so
	Off   bool       `json:"off,omitempty"`   // Value is outside that range
	Since *time.Time `json:"since,omitempty"` // when that began
	Why   string     `json:"why,omitempty"`   // the likely cause, if the events show one
}

const (
	dialsLately = time.Hour          // what a measure looks back on
	dialsUsual  = 7 * 24 * time.Hour // what the usual comes from
	dialsKnow   = 3                  // the hours with landings that it takes
	quietLimit  = 15 * time.Minute   // without a landing, while work waits
	readyLimit  = 30 * time.Minute   // without a new version, while work lands
	runsCounted = 10
	runsNeeded  = 5
	runsLanding = 7 // of runsCounted
)

// span is a time that work was in line. It has no end if it still is.
type span struct{ from, to time.Time }

func (s span) has(t time.Time) bool { return !s.from.After(t) && (s.to.IsZero() || s.to.After(t)) }

// lined is work that was handed over.
type lined struct {
	branch, sha string
	spans       []span // held work isn't in line while it waits for people or other work
	open        bool
}

func (l *lined) enter(t time.Time) {
	if n := len(l.spans); n == 0 || !l.spans[n-1].to.IsZero() {
		l.spans = append(l.spans, span{from: t})
	}
}

func (l *lined) leave(t time.Time) {
	if n := len(l.spans); n > 0 && l.spans[n-1].to.IsZero() {
		l.spans[n-1].to = t
	}
}

// waited is how long it was in line until t, and whether it is then.
func (l *lined) waited(t time.Time) (total time.Duration, waits bool) {
	for _, s := range l.spans {
		if s.from.After(t) {
			break
		}
		if s.has(t) {
			return total + t.Sub(s.from), true
		}
		total += s.to.Sub(s.from)
	}
	return total, false
}

type measured struct {
	at    time.Time
	takes time.Duration
}

type runResult struct {
	at     time.Time
	landed int // pieces of work
	failed []string
}

// flow is what the events say about how work went through.
type flow struct {
	began   time.Time // the first event
	work    []*lined
	landed  []measured  // how long each piece of work was in line
	moved   []time.Time // something landed or was handed back
	runs    []runResult // that landed or failed
	checks  []measured  // the longest check of each run that landed
	slowest map[string][]measured
	ready   []time.Time // a commit passed all that it needs before people can promote it
	stuck   []Event
	broke   []Event // stages that failed
}

// flowOf goes through events, oldest first. The commits that passed all of the stages in
// before are ready.
func flowOf(events []Event, before []string) *flow {
	f := &flow{slowest: map[string][]measured{}}
	if len(events) > 0 {
		f.began = events[0].Time
	}
	bySHA, passed, longest, landings := map[string]*lined{}, map[string]map[string]bool{}, map[string]time.Duration{}, map[string]int{}
	// of finds what an event is about. A handover that replaced another can go by either.
	of := func(e Event) *lined {
		if w := bySHA[e.Commit]; w != nil && w.open {
			return w
		}
		return f.handed(e.Branch)
	}
	leave := func(w *lined, t time.Time) {
		if w == nil {
			return
		}
		// An older handover of the same branch is part of it, unless it went first.
		for _, o := range f.work {
			if o == w || o.open && o.branch == w.branch && !o.spans[0].from.After(w.spans[0].from) {
				o.leave(t)
				o.open = false
			}
		}
	}
	for _, e := range events {
		switch e.Kind {
		case WorkHandedOver:
			if w := bySHA[e.Commit]; w != nil && w.open {
				w.leave(e.Time)
				w.open = false
			}
			w := &lined{branch: e.Branch, sha: e.Commit, open: true}
			w.enter(e.Time)
			f.work, bySHA[e.Commit] = append(f.work, w), w
		case WorkHeld:
			// Work whose checks failed is only set aside for a moment. What trib gets no answer
			// about still waits, or nothing would look wrong if that is all there is.
			if w := bySHA[e.Commit]; w != nil && len(e.Checks) == 0 && e.State != asideState {
				w.leave(e.Time)
			}
		case WorkReleased, WorkChecking:
			if w := bySHA[e.Commit]; w != nil && w.open {
				w.enter(e.Time)
			}
		case WorkReturned:
			leave(of(e), e.Time)
			f.moved = append(f.moved, e.Time)
		case WorkDropped, WorkGone:
			leave(of(e), e.Time)
		case WorkLanded:
			took := time.Duration(e.Seconds * float64(time.Second))
			if w := f.handed(e.Branch); w != nil {
				took, _ = w.waited(e.Time)
				leave(w, e.Time)
			}
			f.landed = append(f.landed, measured{e.Time, took})
			f.moved = append(f.moved, e.Time)
			run := e.Run
			if run == "" { // an older trib landed it
				run = fmt.Sprint(e.Time.Truncate(time.Minute))
			}
			if i, ok := landings[run]; ok {
				f.runs[i].landed++
				break
			}
			landings[run] = len(f.runs)
			f.runs = append(f.runs, runResult{at: e.Time, landed: 1})
			if d := longest[e.Run]; d > 0 && e.Run != "" {
				f.checks = append(f.checks, measured{e.Time, d})
			}
		case RunEnded:
			if e.State == "split" || e.State == "failed" {
				f.runs = append(f.runs, runResult{at: e.Time, failed: e.Checks})
			}
		case CheckPassed:
			if d := time.Duration(e.Seconds * float64(time.Second)); e.Run != "" && d > 0 {
				longest[e.Run] = max(longest[e.Run], d)
				f.slowest[e.Check] = append(f.slowest[e.Check], measured{e.Time, d})
			}
		case StagePassed:
			if !slices.Contains(before, e.Stage) {
				break
			}
			if passed[e.Commit] == nil {
				passed[e.Commit] = map[string]bool{}
			}
			if !passed[e.Commit][e.Stage] {
				passed[e.Commit][e.Stage] = true
				if len(passed[e.Commit]) == len(before) {
					f.ready = append(f.ready, e.Time)
				}
			}
		case StageFailed:
			f.broke = append(f.broke, e)
		case LandingStuck:
			f.stuck = append(f.stuck, e)
		}
	}
	return f
}

// handed finds work by its branch. If that went on since, the name says where the work was.
// What landed is only known by that, as its event has the commit that trib made.
func (f *flow) handed(name string) *lined {
	branch, sha, _ := strings.Cut(name, "@")
	for _, w := range slices.Backward(f.work) {
		if w.open && (w.branch == name || w.branch == branch && sha != "" && strings.HasPrefix(w.sha, sha)) {
			return w
		}
	}
	return nil
}

// settle makes what is in line agree with the queue, which can know more than the events
// that are left.
func (f *flow) settle(requests []Request) {
	inLine := map[string]Request{}
	for _, q := range requests {
		if q.State == QueueStateWaiting || q.State == QueueStateChecking || q.State == QueueStateHeld && (len(q.Checks) > 0 || q.Tries > 0) {
			inLine[q.SHA] = q
		}
	}
	f.work = slices.DeleteFunc(f.work, func(w *lined) bool {
		n := len(w.spans)
		if n == 0 || !w.spans[n-1].to.IsZero() {
			return false
		}
		_, ok := inLine[w.sha]
		delete(inLine, w.sha)
		return !ok
	})
	for _, q := range inLine {
		f.work = append(f.work, &lined{branch: q.Branch, sha: q.SHA, open: true, spans: []span{{from: q.Time}}})
	}
}

func median[T ~int64](some []T) T {
	if len(some) == 0 {
		return 0
	}
	slices.Sort(some)
	n := len(some) / 2
	if len(some)%2 == 0 {
		return (some[n-1] + some[n]) / 2
	}
	return some[n]
}

// within returns those in the hour up to t.
func within(all []measured, t time.Time) (some []time.Duration) {
	for _, m := range all {
		if m.at.After(t.Add(-dialsLately)) && !m.at.After(t) {
			some = append(some, m.takes)
		}
	}
	return some
}

// usually is the median of the hours before the last one, so that an hour in which a lot
// happened counts as much as any other.
func usually(all []measured, now time.Time) time.Duration {
	hours := map[time.Duration][]time.Duration{}
	for _, m := range all {
		if back := now.Sub(m.at); back >= dialsLately && back < dialsUsual {
			hours[back/dialsLately] = append(hours[back/dialsLately], m.takes)
		}
	}
	if len(hours) < dialsKnow {
		return 0
	}
	var medians []time.Duration
	for _, some := range hours {
		medians = append(medians, median(some))
	}
	return median(medians)
}

// normal is what the ranges come from.
type normal struct {
	checks map[string]time.Duration // how long each of those that work needs to land usually takes
	land   time.Duration            // the longest that landing should take, if a team said so
}

// slowest is how long the checks usually take when all have to run, as they run side by side.
func (n normal) slowest() (longest time.Duration) {
	for _, d := range n.checks {
		longest = max(longest, d)
	}
	return longest
}

// toLand is the most that landing should take. A run can already be under way when work is
// handed over, and then it needs its own. That leaves one to spare. It doesn't come from how
// long landing took before, or a slow day would make the next one look fine.
func (n normal) toLand() time.Duration {
	if usual := n.slowest(); n.land == 0 && usual > 0 {
		return max(3*usual, usual+time.Minute)
	}
	return n.land
}

// usualCache keeps what the commits up to one of them say, for an hour of them at most.
type usualCache struct {
	mu     sync.Mutex
	head   string
	at     time.Time
	checks map[string][]measured
}

// usualChecks returns how long the checks usually take, by those that landed work up to a
// commit. A check that is too new to tell is left out.
func (t *Trib) usualChecks(head string, names []string, now time.Time) (map[string]time.Duration, error) {
	c := t.usual
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.head != head || now.Sub(c.at) >= dialsLately {
		ran, err := t.repo.checksOfLandings(head, now.Add(-dialsUsual))
		if err != nil {
			return nil, err
		}
		c.head, c.at, c.checks = head, now, ran
	}
	usual := map[string]time.Duration{}
	for _, name := range names {
		if d := usually(c.checks[name], now); d > 0 {
			usual[name] = d
		}
	}
	return usual, nil
}

// most is the limit for something that usually takes this long. What takes seconds may
// take a minute more.
func most(usual time.Duration) time.Duration {
	if usual == 0 {
		return 0
	}
	return max(usual*3/2, usual+time.Minute)
}

// landingLimit is how long nothing may land while work waits, by how long the checks take.
func landingLimit(checks time.Duration) time.Duration { return max(quietLimit, 3*checks) }

// waiting returns how long the work that was in line at t had waited, longest first.
func (f *flow) waiting(t time.Time) (some []time.Duration) {
	for _, w := range f.work {
		if d, ok := w.waited(t); ok {
			some = append(some, d)
		}
	}
	slices.SortFunc(some, func(a, b time.Duration) int { return int(b - a) })
	return some
}

// lastBefore returns the last of these times that isn't after t.
func lastBefore(all []time.Time, t time.Time) (last time.Time) {
	for _, at := range all {
		if !at.After(t) && at.After(last) {
			last = at
		}
	}
	return last
}

func (f *flow) quiet(t time.Time) time.Duration {
	var oldest time.Time
	for _, w := range f.work {
		for _, s := range w.spans {
			if s.has(t) && (oldest.IsZero() || s.from.Before(oldest)) {
				oldest = s.from
			}
		}
	}
	if oldest.IsZero() {
		return 0
	}
	if last := lastBefore(f.moved, t); last.After(oldest) {
		oldest = last
	}
	return t.Sub(oldest)
}

// wait is the longer of what landed lately and what is still in line, by their medians.
func (f *flow) wait(t time.Time) (time.Duration, bool) {
	landed, waiting := within(f.landed, t), f.waiting(t)
	return max(median(landed), median(waiting)), len(landed)+len(waiting) > 0
}

func (f *flow) lastRuns(t time.Time) (runs []runResult) {
	for _, r := range f.runs {
		if r.at.After(t.Add(-dialsLately)) && !r.at.After(t) {
			runs = append(runs, r)
		}
	}
	return runs[max(0, len(runs)-runsCounted):]
}

func (f *flow) landedOf(t time.Time) (landed, of int) {
	runs := f.lastRuns(t)
	for _, r := range runs {
		if r.landed > 0 {
			landed++
		}
	}
	return landed, len(runs)
}

// unready is how long work has landed without a new version. A pause in which nothing
// landed doesn't count.
func (f *flow) unready(t time.Time) time.Duration {
	last := lastBefore(f.ready, t)
	if last.IsZero() {
		last = f.began
	}
	start, any := last, false
	for _, l := range f.landed {
		if !l.at.After(last) || l.at.After(t) {
			continue
		}
		if l.at.Sub(last) > readyLimit {
			start = l.at
		}
		last, any = l.at, true
	}
	if !any {
		return 0
	}
	return t.Sub(start)
}

// since goes back to when something began that is so now, by the minute.
func (f *flow) since(now time.Time, is func(time.Time) bool) *time.Time {
	t := now
	for back := now; back.After(f.began) && now.Sub(back) < dialsUsual && is(back); back = back.Add(-time.Minute) {
		t = back
	}
	return &t
}

// dials measures how things are now. Without versions nobody promotes any.
func (f *flow) dials(now time.Time, versions bool, n normal) []Dial {
	seconds := func(d time.Duration) *float64 { s := d.Round(time.Millisecond).Seconds(); return &s }
	usualChecks, toLand := n.slowest(), n.toLand()

	quiet := f.quiet(now)
	landing := Dial{Name: DialLanding, Value: seconds(quiet), Limit: landingLimit(usualChecks).Seconds()}
	if landing.Off = quiet.Seconds() > landing.Limit; landing.Off {
		since := now.Add(-quiet)
		landing.Since, landing.Why = &since, f.whyQuiet(since, now)
	}

	wait := Dial{Name: DialWait, Limit: toLand.Seconds(), Set: n.land > 0}
	if took, ok := f.wait(now); ok {
		wait.Value = seconds(took)
		if wait.Off = toLand > 0 && took > toLand; wait.Off {
			wait.Since = f.since(now, func(t time.Time) bool { took, _ := f.wait(t); return took > toLand })
			wait.Why = f.whyWait(now)
		}
	}

	checks := Dial{Name: DialChecks, Limit: most(usualChecks).Seconds()}
	if some := within(f.checks, now); len(some) > 0 {
		took := median(some)
		checks.Value = seconds(took)
		if checks.Off = usualChecks > 0 && took > most(usualChecks); checks.Off {
			checks.Since = f.since(now, func(t time.Time) bool { return median(within(f.checks, t)) > most(usualChecks) })
			checks.Why = f.whyChecks(now, n)
		}
	}

	first := Dial{Name: DialFirst}
	few := func(landed, of int) bool { return of >= runsNeeded && landed*runsCounted < runsLanding*of }
	if landed, of := f.landedOf(now); of >= runsNeeded {
		n := float64(landed)
		first.Value, first.Of, first.Limit = &n, of, float64((runsLanding*of+runsCounted-1)/runsCounted)
		if first.Off = few(landed, of); first.Off {
			first.Since = f.since(now, func(t time.Time) bool { return few(f.landedOf(t)) })
			first.Why = f.whyFailed(now)
		}
	}

	all := []Dial{landing, wait, checks, first}
	if versions {
		took := f.unready(now)
		ready := Dial{Name: DialReady, Value: seconds(took), Limit: readyLimit.Seconds()}
		if ready.Off = took > readyLimit; ready.Off {
			since := now.Add(-took)
			ready.Since, ready.Why = &since, f.whyUnready(since, now)
		}
		all = append(all, ready)
	}
	return all
}

// whyQuiet only names what trib itself ran into. If the checks fail, that is a dial too.
func (f *flow) whyQuiet(since, now time.Time) string {
	stuck, why := 0, ""
	for _, e := range f.stuck {
		if !e.Time.Before(since) && !e.Time.After(now) {
			stuck, why = stuck+1, e.Why
		}
	}
	if stuck > 1 {
		return fmt.Sprintf("trib keeps trying the same work and stops each time, %d times so far. It says “%s”.", stuck, why)
	}
	return ""
}

func (f *flow) whyWait(now time.Time) string {
	var small, most int
	runs := f.lastRuns(now)
	for _, r := range slices.Backward(runs) {
		if r.landed == 0 || r.landed > 3 {
			break
		}
		small, most = small+1, max(most, r.landed)
	}
	if small >= 3 {
		waited := len(f.waiting(now))
		for _, r := range runs[len(runs)-small:] {
			waited = max(waited, len(f.waiting(r.at.Add(-time.Second))))
		}
		if waited > 2*most {
			each := "one piece"
			if most > 1 {
				each = fmt.Sprintf("at most %d pieces", most)
			}
			return fmt.Sprintf("The last %d runs landed %s each, while up to %d waited.", small, each, waited)
		}
	}
	if landed, of := f.landedOf(now); of-landed > 1 {
		return fmt.Sprintf("%d of the last %d runs failed, so their work was tried again.", of-landed, of)
	}
	return ""
}

// whyChecks names the check that takes so much longer than it usually does.
func (f *flow) whyChecks(now time.Time, n normal) string {
	var name string
	var most, takes, usual time.Duration
	for check, all := range f.slowest {
		is, was := median(within(all, now)), n.checks[check]
		if was > 0 && (is-was > most || is-was == most && check < name) {
			name, most, takes, usual = check, is-was, is, was
		}
	}
	if most < time.Second {
		return ""
	}
	return fmt.Sprintf("%s takes %s, and usually %s.", name, takes.Round(time.Second), usual.Round(time.Second))
}

func (f *flow) whyFailed(now time.Time) string {
	failed, times, runs := "", map[string]int{}, 0
	for _, r := range f.lastRuns(now) {
		if r.landed > 0 {
			continue
		}
		runs++
		for _, check := range r.failed {
			times[check]++
			if n := times[check]; n > times[failed] || n == times[failed] && check < failed {
				failed = check
			}
		}
	}
	if failed == "" {
		return ""
	}
	return fmt.Sprintf("%s failed in %d of the %d that didn’t land.", failed, times[failed], runs)
}

func (f *flow) whyUnready(since, now time.Time) string {
	stage, times := "", 0
	for _, e := range f.broke {
		if e.Time.Before(since) || e.Time.After(now) {
			continue
		}
		if e.Stage != stage {
			stage, times = e.Stage, 0
		}
		times++
	}
	switch times {
	case 0:
		return ""
	case 1:
		return stage + " failed."
	}
	return fmt.Sprintf("%s failed %d times.", stage, times)
}

// MeasureDials puts in s whether work goes through as it should. It says nothing about a
// branch where trib lands nothing. This is apart from Snapshot because it reads all events.
func (t *Trib) MeasureDials(branch string, s *Snapshot) error {
	if s.Queue == nil || s.Queue.Worker != nil && s.Queue.Worker.OnlyChecks || len(s.Commits) == 0 {
		return nil
	}
	config, err := t.repo.config(s.Commits[0].SHA)
	if err != nil {
		return err
	}
	events, err := t.Events(branch)
	if err != nil {
		return err
	}
	f := flowOf(events, beforePeople(config))
	if len(f.landed) == 0 {
		return nil
	}
	f.settle(s.Queue.Requests)
	usual, err := t.usualChecks(string(s.Commits[0].SHA), config.Stages[0].Checks, s.Taken)
	if err != nil {
		return err
	}
	s.Dials = f.dials(s.Taken, len(beforePeople(config)) > 0, normal{checks: usual, land: config.Dials.TimeToLand})
	return nil
}

// beforePeople names the stages that a commit goes through once it is on the branch, until
// it can go to the environment that people use, which is the last.
func beforePeople(config *Config) (names []string) {
	for i, stage := range slices.Backward(config.Stages) {
		if i > 0 && stage.Environment != "" {
			for _, s := range config.Stages[1:i] {
				names = append(names, s.Name)
			}
			break
		}
	}
	return names
}
