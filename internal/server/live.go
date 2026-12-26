package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/httpx"
)

const (
	// catchUpEvery is how often the page looks for news while trib watch says when there is
	// some. It would only find what trib watch couldn't tell.
	catchUpEvery = 30 * time.Second
	// pokedEvery limits how often news makes the page ask the remote.
	pokedEvery = 500 * time.Millisecond
	// quietEvery is the same while nobody looks. The page still keeps up with trib watch, so
	// that whoever opens it doesn't wait.
	quietEvery = 5 * time.Second
	// beatEvery is how often a stream says that it is still there.
	beatEvery = 15 * time.Second
	// maxStreams is how many people, or tabs, get news as it comes. More have to ask for it.
	maxStreams = 100
	// maxWaiters is the same for commands that wait. They get far less.
	maxWaiters = 2000
	// maxWatchers is how many trib watch can listen at once. There should be one, or two
	// while one replaces the other.
	maxWatchers = 4
	// slowReader is how long someone can take to receive something.
	slowReader = 20 * time.Second
	// eventsAtOnce is how many events the page gets when it asks.
	eventsAtOnce = 200
	// hooksAtOnce is how many of the forge's messages are read at the same time. Anyone can
	// send some, and only the adapter can tell which are from the forge.
	hooksAtOnce = 2
)

// live passes news on: to the people who look at the page, and to trib watch.
type live struct {
	poked chan struct{}
	came  chan struct{} // somebody looks, after a while in which nobody did

	mu       sync.Mutex
	status   []byte        // what the page draws
	drawn    []byte        // the same without what always differs, and the number of the last event
	changed  chan struct{} // closed when there is something newer
	viewers  int
	waiters  int                // commands that only want to know when something happened
	tribs    int                // trib watch, once or twice
	stop     context.CancelFunc // ends the look for news, which only goes on while somebody is there
	watchers map[chan engine.PageNews]bool
}

func newLive() *live {
	return &live{poked: make(chan struct{}, 1), came: make(chan struct{}, 1), changed: make(chan struct{}), watchers: map[chan engine.PageNews]bool{}}
}

// poke says that there is news.
func (l *live) poke() {
	select {
	case l.poked <- struct{}{}:
	default:
	}
}

// tell passes something on to trib watch, if it listens. It asks for what matters by itself
// too, so nothing depends on this.
func (l *live) tell(n engine.PageNews) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for w := range l.watchers {
		select {
		case w <- n:
		default:
		}
	}
}

func (l *live) watched() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.watchers) > 0
}

// pause is how long to leave between two looks when there is news.
func (l *live) pause() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.viewers+l.waiters == 0 {
		return quietEvery
	}
	return pokedEvery
}

// taken is what differs each time, whether or not there is news.
var taken = regexp.MustCompile(`"taken":"[^"]*",?`)

// follow looks for news until ctx is cancelled.
func (l *live) follow(ctx context.Context, look func(time.Duration) ([]byte, error), happened func() []engine.Event) {
	// Whoever comes first gets what is known, and then what is new.
	for oldest, first := answerWithin, true; ctx.Err() == nil; {
		if status, err := look(oldest); err == nil {
			drawn := taken.ReplaceAll(status, nil)
			if events := happened(); len(events) > 0 {
				drawn = strconv.AppendInt(drawn, events[len(events)-1].N, 10)
			}
			l.mu.Lock()
			if !bytes.Equal(drawn, l.drawn) {
				l.status, l.drawn = status, drawn
				close(l.changed)
				l.changed = make(chan struct{})
			}
			l.mu.Unlock()
		}
		if first {
			oldest, first = refreshEvery, false
			continue
		}
		looked := time.Now()
		wait := refreshEvery
		if l.watched() {
			wait = catchUpEvery
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
			oldest = refreshEvery
		case <-l.came:
			oldest = refreshEvery
		case <-l.poked:
			select {
			case <-ctx.Done():
			case <-time.After(l.pause() - time.Since(looked)):
			case <-l.came:
			}
			oldest = 0
		}
	}
}

// join adds someone who wants news to a number of them. It reports false if there are too many.
func (l *live) join(ctx context.Context, number *int, most int, look func(time.Duration) ([]byte, error), happened func() []engine.Event) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if *number == most {
		return false
	}
	if *number++; l.viewers+l.waiters+l.tribs == 1 {
		l.status, l.drawn = nil, nil // from when somebody last looked
		ctx, l.stop = context.WithCancel(ctx)
		go l.follow(ctx, look, happened)
	} else if l.viewers+l.waiters == 1 && number != &l.tribs {
		select {
		case l.came <- struct{}{}:
		default:
		}
	}
	return true
}

func (l *live) leave(number *int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if *number--; l.viewers+l.waiters+l.tribs == 0 {
		l.stop()
	}
}

// stream starts an answer that goes on, and returns a function that sends the next part.
func stream(w http.ResponseWriter, kind string) (send func(string) error) {
	c := http.NewResponseController(w)
	c.SetReadDeadline(time.Time{}) // the server's is for requests
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Accel-Buffering", "no")
	return func(part string) error {
		c.SetWriteDeadline(time.Now().Add(slowReader))
		if _, err := fmt.Fprint(w, part); err != nil {
			return err
		}
		return c.Flush()
	}
}

// sendUpdates gives a stream the latest status and events until it ends.
func (l *live) sendUpdates(ctx, request context.Context, send func(string) error, happened func() []engine.Event, update func([]byte, []engine.Event) (string, error), beat func() (string, error)) {
	ticker := time.NewTicker(beatEvery)
	defer ticker.Stop()
	for {
		l.mu.Lock()
		status, changed := l.status, l.changed
		l.mu.Unlock()
		var events []engine.Event
		if status != nil {
			events = happened()
		}
		if part, err := update(status, events); err != nil || part != "" && send(part) != nil {
			return
		}
		select {
		case <-request.Done():
			return
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
			if part, err := beat(); err != nil || send(part) != nil {
				return
			}
		}
	}
}

// handler sends people what the page draws, whenever that changes, and what happens. See
// https://html.spec.whatwg.org/multipage/server-sent-events.html for the format.
func (l *live) handler(ctx context.Context, look func(time.Duration) ([]byte, error), happened func() []engine.Event) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.join(ctx, &l.viewers, maxStreams, look, happened) {
			http.Error(w, "too many people are looking", http.StatusServiceUnavailable)
			return
		}
		defer l.leave(&l.viewers)
		send := stream(w, "text/event-stream")
		if send("retry: 2000\n\n") != nil {
			return
		}
		// A browser that lost the connection says what it got last.
		last, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
		first := err != nil
		var sent []byte
		beat := func() (string, error) { return "event: ping\ndata:\n\n", nil }
		l.sendUpdates(ctx, r.Context(), send, happened, func(status []byte, events []engine.Event) (string, error) {
			if status == nil {
				return "", nil
			}
			// This is a change of status or of events, so only one of them may be new.
			var parts strings.Builder
			if !bytes.Equal(status, sent) {
				fmt.Fprintf(&parts, "event: status\ndata: %s\n\n", status)
				sent = status
			}
			if first && len(events) > 0 {
				last = events[len(events)-1].N // the page asks for the ones before
				fmt.Fprintf(&parts, "id: %d\nevent: ping\ndata:\n\n", last)
			}
			first = false
			if len(after(events, last)) > 0 {
				data, err := json.Marshal(news(events, last, eventsAtOnce))
				if err != nil {
					return "", err
				}
				last = events[len(events)-1].N
				fmt.Fprintf(&parts, "id: %d\nevent: happened\ndata: %s\n\n", last, data)
			}
			return parts.String(), nil
		}, beat)
	})
}

// changes tells a command that waits when something happened, to one branch's work or at all.
// What that was is in the repository.
func (l *live) changes(ctx context.Context, branch string, look func(time.Duration) ([]byte, error), happened func() []engine.Event) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("on") != branch {
			http.Error(w, "this page is about "+branch, http.StatusNotFound)
			return
		}
		if !l.join(ctx, &l.waiters, maxWaiters, look, happened) {
			http.Error(w, "too many are waiting", http.StatusServiceUnavailable)
			return
		}
		defer l.leave(&l.waiters)
		work, send := r.FormValue("work"), stream(w, "application/jsonl")
		var seen, matters int64
		latest := func() (string, error) {
			data, err := json.Marshal(engine.Latest{N: matters})
			return string(data) + "\n", err
		}
		first := true
		l.sendUpdates(ctx, r.Context(), send, happened, func(_ []byte, events []engine.Event) (string, error) {
			was := matters
			for _, e := range after(events, seen) {
				if work == "" || e.Branch == work {
					matters = e.N
				}
				seen = e.N
			}
			if first || matters != was {
				first = false
				return latest()
			}
			return "", nil
		}, latest)
	})
}

// watcher tells a trib watch when there is something for it to do.
func (l *live) watcher(ctx context.Context, look func(time.Duration) ([]byte, error), happened func() []engine.Event) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.join(ctx, &l.tribs, maxWatchers, look, happened) {
			http.Error(w, "enough of them are listening", http.StatusServiceUnavailable)
			return
		}
		defer l.leave(&l.tribs)
		news := make(chan engine.PageNews, 16)
		l.mu.Lock()
		l.watchers[news] = true
		l.mu.Unlock()
		defer func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			delete(l.watchers, news)
		}()
		send := stream(w, "application/jsonl")
		next := engine.PageNews{Kind: engine.NewsNone}
		for {
			data, err := json.Marshal(next)
			if err != nil || send(string(data)+"\n") != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case next = <-news:
			case <-time.After(beatEvery):
				next = engine.PageNews{Kind: engine.NewsNone}
			}
		}
	})
}

// pageEvent is an event the way the page shows it.
type pageEvent struct {
	engine.Event
	Text string   `json:"text"`
	Of   []string `json:"of,omitempty"` // what it is a step of, see grouped
}

func after(events []engine.Event, n int64) []engine.Event {
	i := len(events)
	for i > 0 && events[i-1].N > n {
		i--
	}
	return events[i:]
}

// news returns what happened after the event with number last, newest first. It also has
// earlier events that turned out to be steps of something else since.
func news(events []engine.Event, last int64, n int) []pageEvent {
	found, of := []pageEvent{}, grouped(events)
	was := grouped(events[:len(events)-len(after(events, last))])
	for i := len(events) - 1; i >= 0 && len(found) < n; i-- {
		e := events[i]
		if e.N > last || !slices.Equal(was[i], of[i]) {
			found = append(found, pageEvent{e, e.String(), of[i]})
		}
	}
	return found
}

type eventsReply struct {
	Events []pageEvent `json:"events"` // newest first
	More   bool        `json:"more"`   // whether there are older ones
}

// wanted says which events someone looks at. What is empty doesn't matter.
type wanted struct {
	words               []string // in lower case
	work, commit, stage string
	run                 string          // its id
	things              map[string]bool // see about
}

// pageOfEvents returns the newest events that are wanted, before a number if that isn't zero.
func pageOfEvents(events []engine.Event, before int64, want wanted) eventsReply {
	reply, of := eventsReply{Events: []pageEvent{}}, grouped(events)
	want.things = want.about(events, of)
	for i, event := range slices.Backward(events) {
		e := pageEvent{event, event.String(), of[i]}
		if before != 0 && e.N >= before || !want.has(e) {
			continue
		}
		if len(reply.Events) == eventsAtOnce {
			reply.More = true
			break
		}
		reply.Events = append(reply.Events, e)
	}
	return reply
}

// about finds what the work, commit or run that someone looks at was a step of, because all
// that happened there matters, such as the checks of work that landed together.
func (w wanted) about(events []engine.Event, of [][]string) map[string]bool {
	if w.run != "" {
		return around(events, w.run)
	}
	things := map[string]bool{}
	if w.work == "" && w.commit == "" {
		return things
	}
	for i, e := range events {
		if (w.work == "" || e.Branch == w.work) && (w.commit == "" || e.Commit == w.commit && e.Kind == engine.WorkLanded) {
			for _, thing := range of[i] {
				things[thing] = true
			}
		}
	}
	return things
}

// has says the same as matches in web/events.js.
func (w wanted) has(e pageEvent) bool {
	if slices.ContainsFunc(e.Of, func(thing string) bool { return w.things[thing] }) {
		return w.finds(e)
	}
	if w.run != "" || w.work != "" && e.Branch != w.work || w.stage != "" && e.Stage != w.stage ||
		w.commit != "" && e.Commit != w.commit && !slices.Contains(e.Commits, w.commit) {
		return false
	}
	return w.finds(e)
}

func (w wanted) finds(e pageEvent) bool {
	in := strings.ToLower(e.Text + " " + e.By + " " + e.Commit)
	for _, word := range w.words {
		if !strings.Contains(in, word) {
			return false
		}
	}
	return true
}

// forge takes in what the forge sends when something changed there. It has no password,
// but whoever sends it has to sign it.
func (l *live) forge(read func(context.Context, map[string]string, []byte) ([]engine.PageNews, error)) http.HandlerFunc {
	slots := make(chan struct{}, hooksAtOnce)
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-time.After(3 * time.Second):
			http.Error(w, "too busy", http.StatusServiceUnavailable)
			return
		case <-r.Context().Done():
			return
		}
		headers, body, err := httpx.ReadWebhook(w, r)
		if err != nil {
			http.Error(w, "can't read that", http.StatusRequestEntityTooLarge)
			return
		}
		news, err := read(r.Context(), headers, body)
		if errors.Is(err, engine.ErrNotForge) {
			http.Error(w, "wrong or missing signature", http.StatusUnauthorized)
			return
		} else if err != nil {
			// Whoever sent it could be anyone, so only the log has the reason.
			log.Printf("can't read what came from the forge: %v", err)
			http.Error(w, "can't read that", http.StatusBadGateway)
			return
		}
		for _, n := range news {
			l.tell(n)
		}
		if len(news) > 0 {
			l.poke()
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
