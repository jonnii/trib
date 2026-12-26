package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// day makes up the events of a branch, by the minute.
type day struct {
	events []Event
	runs   int
}

var midnight = time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

func minute(m float64) time.Time { return midnight.Add(time.Duration(m * float64(time.Minute))) }

func (d *day) add(m float64, e Event) {
	e.Time = minute(m)
	d.events = append(d.events, e)
}

func (d *day) hand(m float64, name string) {
	d.add(m, Event{Kind: WorkHandedOver, Branch: name, Commit: name + "-sha"})
}

// land has work land together, after checks that took so long, in minutes.
func (d *day) land(m, checks float64, names ...string) {
	d.runs++
	run := fmt.Sprint("run", d.runs)
	if checks > 0 {
		d.add(m, Event{Kind: CheckPassed, Run: run, Check: "test", Branch: names[0], Seconds: checks * 60})
	}
	for _, name := range names {
		d.add(m, Event{Kind: WorkLanded, Run: run, Branch: name, Commit: "landing-" + name})
	}
}

func (d *day) fail(m float64, checks ...string) {
	d.add(m, Event{Kind: RunEnded, State: "failed", Checks: checks})
}

func (d *day) ready(m float64) {
	for _, stage := range []string{"soak", "staging"} {
		d.add(m, Event{Kind: StagePassed, Stage: stage, Commit: fmt.Sprint("at", m)})
	}
}

// humming is five hours in which work lands every 10 minutes, 5 after it was handed over.
func humming() *day {
	d := &day{}
	for m := 0.0; m < 300; m += 10 {
		name := fmt.Sprint("work", m)
		d.hand(m, name)
		d.land(m+5, 3, name)
		d.ready(m + 8)
	}
	return d
}

func (d *day) at(m float64, requests ...Request) map[DialName]Dial {
	return d.with(normal{checks: map[string]time.Duration{"test": 3 * time.Minute, "vet": time.Minute}}, m, requests...)
}

func (d *day) with(n normal, m float64, requests ...Request) map[DialName]Dial {
	return d.in(&Snapshot{Taken: minute(m)}, n, requests)
}

// seen is the dials with all that a snapshot has.
func (d *day) seen(s *Snapshot) map[DialName]Dial {
	var requests []Request
	if s.Queue != nil {
		requests = s.Queue.Requests
	}
	return d.in(s, normal{checks: map[string]time.Duration{"test": 3 * time.Minute, "vet": time.Minute}}, requests)
}

func (d *day) in(s *Snapshot, n normal, requests []Request) map[DialName]Dial {
	slices.SortStableFunc(d.events, func(a, b Event) int { return a.Time.Compare(b.Time) })
	f := flowOf(d.events, []string{"soak", "staging"})
	f.settle(requests)
	all := map[DialName]Dial{}
	for _, dial := range f.dials(s, true, n) {
		all[dial.Name] = dial
	}
	return all
}

func waits(m float64, name string) Request {
	return Request{Branch: name, SHA: name + "-sha", State: QueueStateWaiting, Time: minute(m)}
}

func wantDial(t *testing.T, d Dial, value, limit float64, since float64, why string) {
	t.Helper()
	if d.Value == nil || *d.Value != value || d.Limit != limit || d.Off != (since >= 0) || d.Off && !d.Since.Equal(minute(since)) || !strings.Contains(d.Why, why) || why == "" && d.Why != "" {
		got := "nothing"
		if d.Value != nil {
			got = fmt.Sprint(*d.Value)
		}
		t.Errorf("%s: %s of %v, off %v since %v, because %q; want %v of %v since minute %v", d.Name, got, d.Limit, d.Off, d.Since, d.Why, value, limit, since)
	}
}

const fine = -1

func TestDialsAreQuietWhenAllIsWell(t *testing.T) {
	all := humming().at(300)
	wantDial(t, all[DialLanding], 0, 900, fine, "")
	wantDial(t, all[DialWait], 300, 540, fine, "")
	wantDial(t, all[DialChecks], 180, 270, fine, "")
	wantDial(t, all[DialFirst], 6, 5, fine, "")
	wantDial(t, all[DialReady], 0, 1800, fine, "")
}

func TestDialsAreQuietWhenNothingHappens(t *testing.T) {
	all := humming().at(700)
	for name, d := range all {
		if d.Off {
			t.Errorf("%s is off", name)
		}
	}
	if all[DialWait].Value != nil || all[DialChecks].Value != nil || all[DialFirst].Value != nil {
		t.Errorf("measured what didn't happen: %+v", all)
	}
}

func TestDialsShowThatNothingLands(t *testing.T) {
	d := humming()
	d.hand(296, "stuck")
	for m := 300.0; m < 320; m += 2 {
		d.add(m, Event{Kind: LandingStuck, Why: "context canceled"})
		d.fail(m, "test", "vet")
	}
	// Set aside because of its checks, it still waits to land.
	d.add(318, Event{Kind: WorkHeld, Branch: "stuck", Commit: "stuck-sha", Checks: []string{"test"}})
	q := waits(296, "stuck")
	q.State, q.Checks = QueueStateHeld, []string{"test"}
	all := d.at(320, q)
	wantDial(t, all[DialLanding], 24*60, 900, 296, "10 times so far. It says “context canceled”")
	wantDial(t, all[DialWait], 24*60, 540, 306, "trib keeps trying the same work")
	wantDial(t, all[DialFirst], 0, 7, 304, "10 of the last 10 runs failed, so their work was tried again. test failed in 10 of them.")
}

func TestDialsShowALongQueue(t *testing.T) {
	d := humming()
	var line []Request
	for i := range 12 {
		name := fmt.Sprint("late", i)
		d.hand(300, name)
		if i < 4 {
			d.land(305+5*float64(i), 3, name)
		} else {
			line = append(line, waits(300, name))
		}
	}
	all := d.at(321, line...)
	wantDial(t, all[DialLanding], 60, 900, fine, "")
	wantDial(t, all[DialWait], 21*60, 540, 310, "landed one piece each, while up to 12 waited")
}

func TestDialsShowSlowChecks(t *testing.T) {
	d := humming()
	for m := 300.0; m < 360; m += 10 {
		name := fmt.Sprint("work", m)
		d.hand(m, name)
		d.land(m+6, 5, name)
	}
	wantDial(t, d.at(360)[DialChecks], 300, 270, 335, "test takes 5m, and usually 3m")
}

func TestDialsShowThatNoVersionIsReady(t *testing.T) {
	d := humming()
	for m := 300.0; m < 340; m += 10 {
		name := fmt.Sprint("work", m)
		d.hand(m, name)
		d.land(m+5, 3, name)
		d.add(m+7, Event{Kind: StageFailed, Stage: "soak"})
	}
	wantDial(t, d.at(340)[DialReady], 42*60, 1800, 298, "soak failed 4 times")
	// After a quiet night it counts from the first that landed.
	d = humming()
	d.hand(700, "morning")
	d.land(705, 3, "morning")
	wantDial(t, d.at(710)[DialReady], 5*60, 1800, fine, "")
}

func TestDialsDontCountHeldWork(t *testing.T) {
	d := humming()
	d.hand(300, "asks")
	d.add(301, Event{Kind: WorkHeld, Branch: "asks", Commit: "asks-sha", Why: "needs a person's approval"})
	held := waits(300, "asks")
	held.State = QueueStateHeld
	wantDial(t, d.at(340, held)[DialLanding], 0, 900, fine, "")
	d.add(340, Event{Kind: WorkReleased, Branch: "asks", Commit: "asks-sha"})
	d.land(342, 0, "asks")
	if landed := flowOf(d.events, nil).landed; landed[len(landed)-1].takes != 3*time.Minute {
		t.Errorf("waited %v", landed[len(landed)-1].takes)
	}
}

func TestDialsFollowABranchThatGoesOn(t *testing.T) {
	d := humming()
	d.add(300, Event{Kind: WorkHandedOver, Branch: "on", Commit: "0123456789"})
	d.add(302, Event{Kind: WorkHandedOver, Branch: "on", Commit: "abcdef0123"})
	d.land(303, 3, "on@01234567")
	f := flowOf(d.events, nil)
	if w := f.waiting(minute(304)); len(w) != 1 || w[0] != 2*time.Minute {
		t.Errorf("in line: %v", w)
	}
	// Landing the newest takes all that it is made of along.
	d.add(305, Event{Kind: WorkHandedOver, Branch: "on", Commit: "ffffff0123"})
	d.land(306, 3, "on")
	if w := flowOf(d.events, nil).waiting(minute(307)); len(w) != 0 {
		t.Errorf("in line: %v", w)
	}
}

func TestDialsNeedToKnowWhatIsUsual(t *testing.T) {
	d := &day{}
	d.hand(0, "first")
	d.land(50, 40, "first")
	all := d.with(normal{}, 55)
	for _, name := range []DialName{DialWait, DialChecks} {
		if all[name].Limit != 0 || all[name].Off || all[name].Value == nil {
			t.Errorf("%+v", all[name])
		}
	}
}

func TestATeamSaysHowLongLandingTakes(t *testing.T) {
	d := humming()
	d.hand(296, "slow")
	for _, n := range []normal{{land: 2 * time.Minute}, {land: 2 * time.Minute, checks: map[string]time.Duration{"test": time.Hour}}} {
		if wait := d.with(n, 300)[DialWait]; !wait.Off || !wait.Set || wait.Limit != 120 {
			t.Errorf("%+v", wait)
		}
	}
	if wait := d.at(300)[DialWait]; wait.Set {
		t.Errorf("%+v", wait)
	}
}

func TestWhatIsUsual(t *testing.T) {
	var all []measured
	add := func(hours float64, takes ...time.Duration) {
		for _, d := range takes {
			all = append(all, measured{midnight.Add(-time.Duration(hours * float64(time.Hour))), d})
		}
	}
	add(0.5, time.Hour)     // is what gets compared with it
	add(8*24, 0, 0, 0)      // too long ago
	add(2.5, 9, 9, 9, 9, 9) // a lot in one hour
	add(30.5, 1, 2, 3)      // counts as much as a little in another
	if d := usually(all, midnight); d != 0 {
		t.Errorf("knows %d from two hours", d)
	}
	add(100.5, 4)
	if d := usually(all, midnight); d != 4 {
		t.Errorf("%d", d)
	}
	if d := (normal{checks: map[string]time.Duration{"quick": time.Second}}).toLand(); d != 61*time.Second {
		t.Errorf("checks that take no time leave %v", d)
	}
}

func TestStagesBeforePeople(t *testing.T) {
	c := &Config{Stages: []Stage{{Name: "fast"}, {Name: "soak"}, {Name: "staging", Environment: "s"}, {Name: "production", Environment: "p"}}}
	if got := beforePeople(c); !slices.Equal(got, []string{"soak", "staging"}) {
		t.Error(got)
	}
	c.Stages = c.Stages[:2]
	if got := beforePeople(c); got != nil {
		t.Error(got)
	}
}

func TestStatusDials(t *testing.T) {
	a, b := timedMachines(t)
	s, err := a.Status(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if s.Dials != nil {
		t.Fatalf("%+v", s.Dials)
	}
	a.onTop("work", "origin/main", "one")
	a.handOver()
	b.watch()
	eventually(t, "it is written down", func() bool { return slices.Contains(a.happened(), WorkLanded+" work") })
	if s, err = a.Snapshot(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	if s.Dials != nil {
		t.Fatalf("Snapshot included dials: %+v", s.Dials)
	}
	s, err = a.Status(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Dials) != 4 || s.Dials[0].Off || s.Dials[1].Value == nil {
		t.Fatalf("%+v", s.Dials)
	}
	// What is usual is in the commits, by the check, and only of the ones that are needed.
	head := string(s.Commits[0].SHA)
	ran, err := a.repo.checksOfLandings(head, time.Now().Add(-time.Hour))
	if err != nil || len(ran) == 0 {
		t.Fatalf("%v %v", ran, err)
	}
	a.usual.head, a.usual.at, a.usual.checks = head, time.Now(), map[string][]measured{}
	for back := range 3 {
		at := time.Now().Add(-time.Duration(back+2) * time.Hour)
		a.usual.checks["test"] = append(a.usual.checks["test"], measured{at, time.Minute})
		a.usual.checks["gone"] = append(a.usual.checks["gone"], measured{at, time.Hour})
	}
	if usual, err := a.usualChecks(head, []string{"test", "new"}, time.Now()); err != nil || len(usual) != 1 || usual["test"] != time.Minute {
		t.Errorf("%v %v", usual, err)
	}
}
