package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

const (
	// askOutputAgain is how long trib watch can say nothing about what somebody looks at
	// before the page asks for it again. It says something at least every 10 seconds.
	askOutputAgain = 12 * time.Second
	// mostPrinted is how large a part of what a check printed can be on its way here. It is
	// far more than trib watch keeps, because of how JSON writes some characters.
	mostPrinted = 1 << 20
	// longestTape is how long the name of a tape can be.
	longestTape = 64
)

// outputs has what the checks print that somebody looks at now. Trib watch only sends it then.
type outputs struct {
	live *live

	mu      sync.Mutex
	viewers int
	by      map[string]*output
}

type output struct {
	engine.Tape
	viewers int
	asked   time.Time     // when trib watch was last asked for it, or last said something
	gone    bool          // trib watch doesn't have it
	changed chan struct{} // closed when something is different
}

func newOutputs(l *live) *outputs { return &outputs{live: l, by: map[string]*output{}} }

func (o *outputs) join(tape string) *output {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.viewers == maxStreams {
		return nil
	}
	out := o.by[tape]
	if out == nil {
		out = &output{changed: make(chan struct{})}
		o.by[tape] = out
	}
	o.viewers++
	out.viewers++
	return out
}

func (o *outputs) leave(tape string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.viewers--
	if o.by[tape].viewers--; o.by[tape].viewers == 0 {
		delete(o.by, tape)
	}
}

// ask has trib watch send what a check printed, unless it is at it.
func (o *outputs) ask(tape string, out *output) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if time.Since(out.asked) >= askOutputAgain {
		out.asked = time.Now()
		o.live.tell(engine.PageNews{Kind: engine.NewsOutput, Tape: tape})
	}
}

// take hears from trib watch. The answer says whether anybody still looks.
func (o *outputs) take(w http.ResponseWriter, r *http.Request) {
	var p engine.Printed
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, mostPrinted)).Decode(&p); err != nil {
		http.Error(w, "that isn't what a check printed", http.StatusBadRequest)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	out := o.by[p.Tape]
	if out == nil {
		http.Error(w, "nobody looks at that", http.StatusGone)
		return
	}
	out.asked = time.Now()
	if gone := p.Gone; p.Text != "" || gone != out.gone {
		out.gone = gone
		if !gone {
			out.Put(p.From, p.Text)
		}
		close(out.changed)
		out.changed = make(chan struct{})
	}
	w.WriteHeader(http.StatusNoContent)
}

// shown is what people get. It goes on from what they have if that ends where this starts.
type shown struct {
	From  int64  `json:"from"`
	To    int64  `json:"to"`
	Text  string `json:"text"`
	State string `json:"state,omitempty"` // why there is nothing more: gone, or away without trib watch
}

// follow sends someone what a check prints, as server-sent events, until they leave.
func (o *outputs) follow(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tape := r.FormValue("tape")
		if tape == "" || len(tape) > longestTape {
			http.Error(w, "which check?", http.StatusBadRequest)
			return
		}
		out := o.join(tape)
		if out == nil {
			http.Error(w, "too many people are looking", http.StatusServiceUnavailable)
			return
		}
		defer o.leave(tape)
		send := stream(w, "text/event-stream")
		if send("retry: 2000\n\n") != nil {
			return
		}
		look := time.NewTicker(askOutputAgain / 4)
		defer look.Stop()
		var last shown
		for beat := time.Now(); ; {
			o.ask(tape, out)
			o.mu.Lock()
			gone, changed := out.gone, out.changed
			o.mu.Unlock()
			next := shown{}
			next.Text, next.From, next.To, _ = out.Since(last.To)
			switch {
			case gone:
				next.State = "gone"
			case !o.live.watched():
				next.State = "away"
			}
			part := ""
			if next.Text != "" || next.State != last.State {
				data, err := json.Marshal(next)
				if err != nil {
					return
				}
				part = fmt.Sprintf("event: printed\ndata: %s\n\n", data)
				last = next
			} else if time.Since(beat) >= beatEvery {
				part = "event: ping\ndata:\n\n"
			}
			if part != "" {
				if send(part) != nil {
					return
				}
				beat = time.Now()
			}
			select {
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			case <-changed:
			case <-look.C:
			}
		}
	}
}
