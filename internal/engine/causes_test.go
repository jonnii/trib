package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// crowd fills both workers while a verified successor waits for the landing.
func crowd(m float64) *Snapshot {
	job := func(check string, since float64) PoolJob {
		return PoolJob{Check: CheckName(check), Kind: "fast", Since: minute(since)}
	}
	full := WorkerStatus{Take: map[string]int{"fast": 2, "other": 1}, Most: 2, Running: map[string]int{"fast": 2}, Jobs: []PoolJob{job("test", m-1), job("test", m-1)}}
	s := &Snapshot{Taken: minute(m), Stages: []StageSnapshot{{Name: "fast", Checks: []CheckStatus{{Name: "test"}, {Name: "vet"}}}, {Name: "soak"}},
		Queue: &Queue{Worker: &Worker{State: WorkerStateOnline, Pool: &PoolStatus{Workers: []WorkerStatus{full, full},
			Waiting: map[string]int{"fast": 6, "soak": 1}, Next: []PoolJob{job("test", m-1), job("vet", m-1), {Check: "soak", Kind: "soak", Since: minute(m - 12)}}}}}}
	for i := range 5 {
		q := waits(m-13, fmt.Sprint("crowd", i))
		q.State, q.Run, q.Among, q.Since = QueueStateChecking, fmt.Sprint("crowded", i), i, minute(m-2)
		if i > 0 {
			q.Ahead, q.Among, q.Run = 1, 4, "next"
		}
		s.Queue.Requests = append(s.Queue.Requests, q)
	}
	return s
}

// jammed is the events for that.
func jammed(m float64) *day {
	d := humming()
	for i := range 5 {
		d.hand(m-13, fmt.Sprint("crowd", i))
	}
	d.add(m-1, Event{Kind: CheckPassed, Run: "next", Check: "test", Seconds: 180})
	d.add(m-1, Event{Kind: CheckSkipped, Run: "next", Check: "vet"})
	return d
}

// wantCauses compares what is found with "kind: a part of what it says", and that all say
// what to do.
func wantCauses(t *testing.T, d Dial, want ...string) {
	t.Helper()
	var got []string
	same := len(d.Causes) == len(want)
	for i, c := range d.Causes {
		got = append(got, fmt.Sprintf("%s: %s %s", c.Kind, c.What, c.Do))
		if same {
			kind, part, _ := strings.Cut(want[i], ": ")
			same = string(c.Kind) == kind && strings.Contains(c.What+" "+c.Do, part) && c.Do != ""
		}
	}
	if !same {
		t.Errorf("%s has\n  %s\nwant\n  %s", d.Name, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestCausesOfWorkThatWaits(t *testing.T) {
	busy, turn := "busy: 2 runs are being checked side by side, but the 2 workers have room only for 4 checks at once. So 7 checks wait. If nothing more is handed over, these are through in about 5m.",
		"turn: 4 pieces of work have passed their checks and wait for the run that is landing now, which has taken 2m so far."
	for name, c := range map[string]struct {
		change func(*Snapshot, *PoolStatus)
		want   []string
	}{
		"isolating failures": {func(s *Snapshot, _ *PoolStatus) {
			for i := range s.Queue.Requests {
				s.Queue.Requests[i].Ahead = 0
			}
		}, []string{"busy: lower -split-concurrency"}},
		"full workers":       {func(*Snapshot, *PoolStatus) {}, []string{busy, turn}},
		"full of other work": {func(_ *Snapshot, p *PoolStatus) { p.Workers[1].Running = map[string]int{"fast": 1, "soak": 1} }, []string{busy, turn}},
		"room left": {func(_ *Snapshot, p *PoolStatus) { p.Workers[1].Running = map[string]int{"fast": 1} },
			[]string{"turn: The next batch can use these results"}},
		"no workers": {func(_ *Snapshot, p *PoolStatus) { p.Workers = nil }, []string{"workers: No worker is connected, and 6 checks wait for one.", turn}},
		"none that takes them": {func(_ *Snapshot, p *PoolStatus) {
			for i := range p.Workers {
				p.Workers[i].Take = map[string]int{"soak": 1}
			}
		}, []string{"workers: No worker takes the checks of fast", turn}},
		"a silent watcher": {func(s *Snapshot, _ *PoolStatus) {
			s.Queue.Worker.State, s.Queue.Worker.Updated = WorkerStateQuiet, minute(310)
		}, []string{"watcher: hasn’t reported for 6m.", busy, turn}},
		"a stopped line": {func(s *Snapshot, _ *PoolStatus) { s.Queue.Stopped = &Stop{Checks: []string{"test"}} },
			[]string{"stopped: test fails on a commit that passed before", busy, turn}},
		"nothing known": {func(s *Snapshot, _ *PoolStatus) {
			s.Queue.Worker = nil
			for i := range s.Queue.Requests {
				s.Queue.Requests[i].State, s.Queue.Requests[i].Run = QueueStateWaiting, ""
			}
		}, []string{"line: 5 pieces of work in line, the longest for 13m."}},
	} {
		t.Run(name, func(t *testing.T) {
			s := crowd(316)
			c.change(s, s.Queue.Worker.Pool)
			wantCauses(t, jammed(316).seen(s)[DialWait], c.want...)
		})
	}
}

func TestCausesOfAStageThatIsLate(t *testing.T) {
	late := func(change func(*Snapshot)) Dial {
		d, s := jammed(330), crowd(330)
		d.land(312, 3, "late")
		change(s)
		return d.seen(s)[DialReady]
	}
	wantCauses(t, late(func(*Snapshot) {}), "stage: soak has waited 12m for a worker, because the checks of work that is landing go first.")
	since := minute(326)
	wantCauses(t, late(func(s *Snapshot) {
		s.Queue.Worker.Pool.Next = nil
		s.Stages[1] = StageSnapshot{Name: "soak", State: StageStateChecking, Checks: []CheckStatus{{Name: "soak", State: CheckStateRunning, Started: &since}}}
	}), "stage: soak is being checked. It has run for 4m.")
}

func TestCausesOfSlowChecks(t *testing.T) {
	d := humming()
	for m := 300.0; m < 360; m += 10 {
		name := fmt.Sprint("work", m)
		d.hand(m, name)
		for _, check := range []string{"vet", "lint"} {
			d.add(m+6, Event{Kind: CheckPassed, Run: fmt.Sprint("run", d.runs+1), Check: check, Branch: name, Seconds: 120})
		}
		d.land(m+6, 5, name)
	}
	minutes := func(test, vet, lint float64) normal {
		return normal{checks: map[string]time.Duration{"test": time.Duration(test * float64(time.Minute)), "vet": time.Duration(vet * float64(time.Minute)), "lint": time.Duration(lint * float64(time.Minute))}}
	}
	wantCauses(t, d.with(minutes(3, 2, 2), 360)[DialChecks], "slow: test takes 5m, and usually 3m. Most others take as long as ever")
	wantCauses(t, d.with(minutes(3, 1, 1), 360)[DialChecks], "slow: 3 of 3 checks take longer than usual, test most: 5m instead of 3m. When most get slower at once")
}

func TestCausesOfRunsThatFail(t *testing.T) {
	d := humming()
	for m := 300.0; m < 312; m += 2 {
		d.fail(m, "test")
	}
	s := &Snapshot{Taken: minute(315), Stages: []StageSnapshot{{Name: "fast"}}}
	wantCauses(t, d.seen(s)[DialFirst], "failing: test failed in 6 of them. Look at what test printed.")
	s.Stages[0].Flaky = []Flake{{Check: "test", Time: minute(200)}, {Check: "vet", Time: minute(200)}, {Check: "test", Time: minute(-2000)}}
	wantCauses(t, d.seen(s)[DialFirst], "failing: also failed and then passed on the same files, 1 time.")
}

func TestCausesThatAreOver(t *testing.T) {
	d := humming()
	d.hand(300, "slow1")
	d.hand(300, "slow2")
	d.land(330, 3, "slow1", "slow2")
	d.hand(339, "next")
	wantCauses(t, d.at(340, waits(339, "next"))[DialWait], "passed: What is in line now has waited 1m at most.")
}

func TestNothingToExplain(t *testing.T) {
	for name, d := range humming().at(300) {
		if name != DialWait { // it takes over half of its limit
			wantCauses(t, d)
		}
	}
}

func TestTimesInWords(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0s", 65400 * time.Millisecond: "1m 5s", 2 * time.Minute: "2m", 12*time.Minute + 31*time.Second: "12m", 83 * time.Minute: "1h 23m", 52 * time.Hour: "52h",
	} {
		if got := inWords(d); got != want {
			t.Errorf("%v is %q, want %q", d, got, want)
		}
	}
}
