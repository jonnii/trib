package engine

import (
	"slices"
	"strings"
	"time"
)

// Away is what happened to a branch while somebody didn't look: what landed, and what went
// wrong and is fine again. What still needs somebody is in the Snapshot.
type Away struct {
	// From is later than what was asked for if the landings don't go back that far.
	From   time.Time     `json:"from"`
	To     time.Time     `json:"to"`
	Landed []PastLanding `json:"landed"` // newest first
	Fixed  []FixedWork   `json:"fixed"`  // the same
	// Paused has when nothing landed for longer than is normal although work waited.
	Paused   []Pause     `json:"paused"`   // oldest first
	Hotfixes []HotfixOut `json:"hotfixes"` // the same
}

// FixedWork was handed back, and landed later.
type FixedWork struct {
	Title    string    `json:"title"`
	By       string    `json:"by"`
	Times    int       `json:"times"`    // that it was handed back
	Conflict bool      `json:"conflict"` // each time only because it conflicted with something
	Back     time.Time `json:"back"`     // the first time
	Landed   time.Time `json:"landed"`
}

// Pause is a time without a landing.
type Pause struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// HotfixOut is a hotfix that got to the environment it was for.
type HotfixOut struct {
	Title string    `json:"title"`
	Stage string    `json:"stage"`
	Time  time.Time `json:"time"`
}

// Away returns what happened between two times. The snapshot is of how things are now.
func (t *Reader) Away(branch string, s *Snapshot, from, to time.Time) (*Away, error) {
	if s == nil || len(s.Commits) == 0 {
		return &Away{From: from, To: to, Landed: []PastLanding{}, Fixed: []FixedWork{}, Paused: []Pause{}, Hotfixes: []HotfixOut{}}, nil
	}
	landings, err := t.repo.pastLandings(string(s.Commits[0].SHA))
	if err != nil {
		return nil, err
	}
	events, err := t.Events(branch)
	if err != nil {
		return nil, err
	}
	oldest := time.Now().Add(-historyTime)
	if len(landings) >= historyMost {
		oldest = landings[0].Time
	}
	if from.Before(oldest) {
		from = oldest
	}
	var requests []Request
	if s.Queue != nil {
		requests = s.Queue.Requests
	}
	limit := quietLimit
	for _, d := range s.Dials {
		if d.Name == DialLanding && d.Limit > 0 {
			limit = time.Duration(d.Limit * float64(time.Second))
		}
	}
	a := awayOf(events, requests, limit, from, to)
	for _, l := range slices.Backward(landings) {
		if l.Time.Before(from) || l.Time.After(to) {
			continue
		}
		l.Phases, l.Ran = nil, nil // the charts are about those
		a.Landed = append(a.Landed, l)
	}
	return a, nil
}

// awayOf goes through events, oldest first, for all but the landings.
func awayOf(events []Event, requests []Request, limit time.Duration, from, to time.Time) *Away {
	a := &Away{From: from, To: to, Landed: []PastLanding{}, Fixed: []FixedWork{}, Paused: []Pause{}, Hotfixes: []HotfixOut{}}
	during := func(t time.Time) bool { return !t.Before(from) && !t.After(to) }
	// Work that goes on after it was handed over has the commit behind its name.
	branchOf := func(e Event) string { name, _, _ := strings.Cut(e.Branch, "@"); return name }
	type work struct{ branch, title string }
	back, fixed, hotfixes := map[string][]Event{}, map[work]int{}, map[string]string{}
	for _, e := range events {
		if e.Time.After(to) {
			break
		}
		switch e.Kind {
		case WorkReturned:
			back[branchOf(e)] = append(back[branchOf(e)], e)
		case WorkDropped, WorkGone:
			delete(back, branchOf(e))
		case WorkLanded:
			before := back[branchOf(e)]
			delete(back, branchOf(e))
			if len(before) == 0 || !during(e.Time) {
				continue
			}
			w, last := work{branchOf(e), before[len(before)-1].Title}, before[len(before)-1]
			i, known := fixed[w]
			if !known {
				i, fixed[w] = len(a.Fixed), len(a.Fixed)
				a.Fixed = append(a.Fixed, FixedWork{Title: last.Title, By: last.By, Conflict: true, Back: before[0].Time})
			}
			f := &a.Fixed[i]
			f.Times, f.Landed = f.Times+len(before), e.Time
			f.Conflict = f.Conflict && !slices.ContainsFunc(before, func(e Event) bool { return !strings.HasPrefix(e.Why, "conflicts with ") })
		case HotfixLanded:
			hotfixes[e.Commit] = e.Title
		case EnvironmentChanged:
			if title, ok := hotfixes[e.Commit]; ok && during(e.Time) {
				a.Hotfixes = append(a.Hotfixes, HotfixOut{Title: title, Stage: e.Stage, Time: e.Time})
			}
		}
	}
	slices.SortStableFunc(a.Fixed, func(x, y FixedWork) int { return y.Landed.Compare(x.Landed) })
	f := flowOf(events, nil)
	f.settle(requests)
	for _, moved := range f.moved {
		if !during(moved) {
			continue
		}
		before := moved.Add(-time.Nanosecond)
		if quiet := f.quiet(before); quiet > limit {
			a.Paused = append(a.Paused, Pause{From: before.Add(-quiet), To: moved})
		}
	}
	return a
}
