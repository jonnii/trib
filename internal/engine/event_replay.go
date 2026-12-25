package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// keepEvents is how many are kept at least. Once there are twice as many, the older
// half goes.
const keepEvents = 5000

// eventHistory holds the reports and visible events reconstructed from the log.
// The owning eventLog guards it with mu.
type eventHistory struct {
	events []Event // oldest first, without the ones that aren't shown and without changes
	last   int64   // the number of the newest one, shown or not
	since  int     // how many there are, shown or not, since the log was cut short
	state  state
	heard  map[string]heard // who speaks for the reports
	known  *knownWork       // what they say about the refs
}

func newEventHistory() eventHistory {
	return eventHistory{state: state{}, heard: map[string]heard{}, known: newKnownWork()}
}

// state has what the reports say after some events, by what Changes calls them.
type state map[string]any

func (s state) take(e Event) error {
	for name, changes := range e.Changes {
		for _, change := range changes {
			now, err := change.make(s[name])
			if err != nil {
				return fmt.Errorf("event %d, %s: %w", e.N, name, err)
			}
			s[name] = now
		}
	}
	return nil
}

func (l *eventHistory) take(added []Event) error {
	for _, e := range added {
		if e.N <= l.last {
			// The log was cut short, and starts again with what was here already.
			*l = newEventHistory()
		}
		if err := l.state.take(e); err != nil {
			return err
		}
		l.hear(e)
		l.known.take(e)
		l.last = e.N
		l.since++
		if e.Kind != Noted {
			l.events = append(l.events, e.plain())
		}
	}
	if len(l.events) > 2*keepEvents {
		l.events = slices.Clone(l.events[len(l.events)-keepEvents:])
	}
	return nil
}

// plain leaves out what an event changes in the reports.
func (e Event) plain() Event {
	e.Changes, e.Writers, e.Known, e.about, e.now, e.part, e.once = nil, nil, nil, "", nil, "", 0
	return e
}

// batch numbers events and works out what they change, and has the reports as they are
// after that. It leaves out what changes nothing.
func (l *eventLog) batch(events []Event) (batch []Event, now state, err error) {
	now = maps.Clone(l.state)
	by := cloneHeard(l.heard)
	for _, e := range events {
		if e.about != "" {
			var report any
			if err := json.Unmarshal(e.now, &report); err != nil {
				return nil, nil, err
			}
			if changes := edits(now[e.about], report); len(changes) > 0 {
				e.Changes = map[string][]edit{e.about: changes}
				l.speaks(&e, e.about, by)
			}
			now[e.about] = report
		}
		if e.claims != "" && !l.takenOver(e.claims) {
			l.speaks(&e, e.claims, by)
		}
		if e.Kind == Noted && len(e.Changes) == 0 && len(e.Writers) == 0 {
			continue
		}
		e.N = l.last + 1 + int64(len(batch))
		batch = append(batch, e)
	}
	return batch, now, nil
}

// shorten returns what the log starts again with: the last events, and then all that the
// reports say, and what the events that are gone did about the refs. Without that, the next
// trib watch would take what it finds there for news.
func (l *eventLog) shorten(batch []Event, now state) (kept []Event) {
	kept = make([]Event, 0, keepEvents+1)
	for _, list := range [][]Event{batch, l.events} {
		for i := len(list) - 1; i >= 0 && len(kept) < keepEvents; i-- {
			if list[i].Kind != Noted {
				kept = append(kept, list[i].plain())
			}
		}
	}
	slices.Reverse(kept)
	last := batch[len(batch)-1]
	all := Event{N: last.N + 1, Time: last.Time, Kind: Noted, Changes: map[string][]edit{}, Writers: l.writers(), Known: l.known.clone()}
	for _, e := range batch {
		all.Known.take(e)
		for name, w := range e.Writers {
			if all.Writers == nil {
				all.Writers = map[string]Writer{}
			}
			all.Writers[name] = w
		}
	}
	for name, report := range now {
		all.Changes[name] = []edit{{To: report}}
	}
	return append(kept, all)
}
