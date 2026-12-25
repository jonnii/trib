package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// While trib watch is replaced by a newer one, both run side by side for a while, and the
// older one still has something to say when it ends. What the newer one said must stand. So
// the events say which of them speaks for each report, and as a push only gets there if it
// adds to the events that are there, the older one always finds out before it says more.

// Writer is a run of trib watch. The one that began last speaks for a report.
type Writer struct {
	ID    string    `json:"id"`
	Began time.Time `json:"began"`
}

func newWriter() *Writer {
	id := make([]byte, 6)
	rand.Read(id)
	return &Writer{hex.EncodeToString(id), time.Now().UTC()}
}

// before says whether another one began later.
func (w Writer) before(other Writer) bool {
	if w.Began.Equal(other.Began) {
		return w.ID < other.ID
	}
	return w.Began.Before(other.Began)
}

// heard is who speaks for a report, and when that last did.
type heard struct {
	Writer
	at time.Time
}

// observing stands for all that an observer writes down, which isn't about a report.
const observing = "observing"

var errTakenOver = errors.New("a newer trib watch has taken over")

// takenOver says whether a newer writer speaks for something. If that wasn't heard for long,
// it may be gone, and then the older one goes on. It needs mu.
func (l *eventLog) takenOver(name string) bool {
	if l.writer == nil || name == "" {
		return false
	}
	by, ok := l.heard[name]
	return ok && l.writer.before(by.Writer) && time.Since(by.at) < quietAfter
}

// allowed leaves out what is no longer for this writer to say, and puts back what it said if
// a trib that knows nothing of this wrote over it. It needs mu.
func (l *eventLog) allowed(events []Event) ([]Event, error) {
	if l.writer == nil {
		return events, nil
	}
	var kept []Event
	said := map[string]bool{}
	for _, e := range events {
		if e.claims != "" || !l.takenOver(e.part) {
			kept = append(kept, e)
			said[e.about] = true
			continue
		}
		if e.must {
			return nil, errTakenOver
		}
	}
	for _, name := range l.overwritten() {
		if said[name] {
			continue
		}
		data, err := json.Marshal(l.said[name])
		if err != nil {
			return nil, err
		}
		kept = append(kept, follow(nil, changing(nil, name, data))...)
	}
	return kept, nil
}

// overwritten has the reports that say something else than what this writer said last, though
// no newer one speaks for them. It needs mu.
func (l *eventLog) overwritten() (names []string) {
	if l.writer == nil || !l.others {
		return nil
	}
	for name, said := range l.said {
		by := l.heard[name]
		if l.writer.before(by.Writer) || by.ID == l.writer.ID && strings.HasPrefix(name, "live/") {
			continue // someone can also check a stage with trib run
		}
		if !reflect.DeepEqual(l.state[name], said) {
			names = append(names, name)
		}
	}
	l.others = len(names) > 0
	return names
}

// remember keeps what this writer wants the reports to say. It needs mu.
func (l *eventLog) remember(events []Event) error {
	if l.writer == nil {
		return nil
	}
	for _, e := range events {
		if e.about == "" {
			continue
		}
		var report any
		if err := json.Unmarshal(e.now, &report); err != nil {
			return err
		}
		l.said[e.about] = report
	}
	return nil
}

// speaks notes in an event who speaks for something from then on, if that is new.
func (l *eventLog) speaks(e *Event, name string, now map[string]heard) {
	if l.writer == nil || now[name].ID == l.writer.ID {
		return
	}
	if e.Writers == nil {
		e.Writers = map[string]Writer{}
	}
	e.Writers[name] = *l.writer
	now[name] = heard{*l.writer, e.Time}
}

// hear takes in who speaks for what.
func (l *eventHistory) hear(e Event) {
	for name, w := range e.Writers {
		l.heard[name] = heard{w, e.Time}
	}
	for name := range e.Changes {
		if by, ok := l.heard[name]; ok && e.Time.After(by.at) {
			by.at = e.Time
			l.heard[name] = by
		}
	}
}

func (l *eventHistory) writers() map[string]Writer {
	if len(l.heard) == 0 {
		return nil
	}
	all := map[string]Writer{}
	for name, by := range l.heard {
		all[name] = by.Writer
	}
	return all
}

// takenOver says whether a newer trib watch speaks for something, as of the last fetch.
func (r *recorder) takenOver(name string) bool {
	if r == nil {
		return false
	}
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	r.log.catchUp() // if that fails, the next push finds out
	return r.log.takenOver(name)
}

// disturbed says whether something has to be put back.
func (r *recorder) disturbed() bool {
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	return r.log.catchUp() == nil && len(r.log.overwritten()) > 0
}

// claim makes this trib watch the one that speaks for something. An older one can't add to it
// any more after that.
func (r *recorder) claim(ctx context.Context, name string) error {
	if r == nil || r.log.writer == nil {
		return nil
	}
	if err := r.flush(ctx, nil, Event{Kind: Noted, claims: name}); err != nil {
		return fmt.Errorf("taking over from an earlier trib watch: %w", err)
	}
	return nil
}

// takeOver claims a report and reads what it said last.
func (r *recorder) takeOver(ctx context.Context, repo Repo, ref string, into any) error {
	name := strings.TrimPrefix(ref, protocol.Root)
	if err := r.claim(ctx, name); err != nil {
		return err
	}
	return r.readClaimed(repo, ref, into)
}

func (r *recorder) readClaimed(repo Repo, ref string, into any) error {
	if r != nil && r.log.writer != nil {
		name := strings.TrimPrefix(ref, protocol.Root)
		// The ref may have changed since the last fetch, but the events are up to date now.
		r.log.mu.Lock()
		last, ok := r.log.state[name]
		data, err := json.Marshal(last)
		r.log.mu.Unlock()
		if ok && err == nil {
			return json.NewDecoder(bytes.NewReader(data)).Decode(into)
		}
	}
	return repo.readReport(ref, into)
}

func cloneHeard(h map[string]heard) map[string]heard {
	if h == nil {
		return map[string]heard{}
	}
	return maps.Clone(h)
}
