package engine

import (
	"fmt"
	"slices"
	"testing"
)

// Three pieces of work are tried together, and one is broken. Every event of a run names it,
// and the runs that a failure led to say so.
func TestEventsNameTheRunTheyBelongTo(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("one", "one", "")
		a.handOver()
		a.work("bad", "broken", "")
		a.handOver()
		a.work("two", "two", "")
		a.handOver()
		base := a.remoteMain()
		stop := b.watch()
		eventually(t, "the queue is done", func() bool {
			q := a.queued()
			return len(q.Landed) == 2 && len(q.Requests) == 1 && q.Requests[0].State == "returned"
		})
		eventually(t, "all of it is written down", func() bool {
			all := a.happened()
			return inOrder(all, "work-returned bad") && inOrder(all, "work-landed one") && inOrder(all, "work-landed two")
		})
		stop()

		events, err := a.Events("main")
		if err != nil {
			t.Fatal(err)
		}
		first := ""
		runs, back := map[string][]Event{}, Event{}
		for _, e := range events {
			switch e.Kind {
			case WorkChecking, CheckStarted, CheckFailed, RunEnded, WorkLanded, WorkReturned:
				if e.Branch != "" && e.Run == "" {
					t.Errorf("%s says nothing about its run", e)
				}
				if first == "" {
					first = e.Run
				}
				if e.Branch != "" {
					runs[e.Run] = append(runs[e.Run], e)
				}
				if e.Kind == WorkReturned {
					back = e
				}
			}
		}
		var kinds []string
		for _, e := range runs[first] {
			kinds = append(kinds, string(e.Kind))
			if e.Kind == WorkChecking && (e.Among != 3 || e.From != "" || e.Base != base) {
				t.Errorf("tried together: %+v", e)
			}
		}
		if want := []string{WorkChecking, WorkChecking, WorkChecking, CheckStarted, CheckFailed, RunEnded}; !slices.Equal(kinds, want) {
			t.Errorf("the first run was %v", kinds)
		}
		if end := runs[first][len(runs[first])-1]; end.State != RunSplit || !slices.Equal(end.Checks, []string{"good"}) {
			t.Errorf("it ended with %+v", end)
		}
		fromFirst := 0
		for id, of := range runs {
			if id == first {
				continue
			}
			if of[0].Kind == WorkChecking && of[0].From == first {
				fromFirst++
			}
			for _, e := range of {
				if e.Kind == WorkLanded && e.Base == "" {
					t.Errorf("nothing says what it landed on: %+v", e)
				}
			}
		}
		if fromFirst == 0 {
			t.Error("no run says that it was split from the first")
		}
		last := runs[back.Run]
		if i := slices.IndexFunc(last, func(e Event) bool { return e.Kind == RunEnded }); i < 0 || last[i].State != RunFailed || last[i].Branch != "bad" {
			t.Errorf("the broken work ended with %+v", last)
		}
		if open := a.openRuns(); open != "" {
			t.Error(open)
		}
		// The commits have it too, for whoever starts from those.
		for _, l := range a.queued().Landed {
			if len(runs[l.Run]) == 0 {
				t.Errorf("%s landed in run %q, which no event is about", l.Branch, l.Run)
			}
		}
	}, a, b)
}

// openRuns says what doesn't add up about the runs in the events: one that never ended, or
// more than once, or that was split from one nobody has heard of.
func (f *fixture) openRuns() string {
	f.t.Helper()
	f.happened() // fetches them
	events, err := f.Events("main")
	if err != nil {
		f.t.Fatal(err)
	}
	seen, ended, from := map[string]bool{}, map[string]int{}, map[string]string{}
	for _, e := range events {
		switch e.Kind {
		case WorkChecking, CheckStarted, WorkReturned, WorkLanded, RunEnded:
			if e.Branch == "" {
				continue // that is about a stage
			}
			if e.Run == "" {
				return fmt.Sprintf("no run in %s", e)
			}
			seen[e.Run] = true
			if e.From != "" {
				from[e.Run] = e.From
			}
			if e.Kind == RunEnded || e.Kind == WorkLanded && ended[e.Run] == 0 {
				ended[e.Run]++
			}
		}
	}
	for run := range seen {
		if ended[run] != 1 {
			return fmt.Sprintf("run %s ended %d times", run, ended[run])
		}
		if from[run] != "" && !seen[from[run]] {
			return fmt.Sprintf("run %s is from %s", run, from[run])
		}
	}
	return ""
}
