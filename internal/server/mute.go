package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

// mutePath is where the page sends what somebody decided about a test.
const mutePath = "/mute"

// muteDesk holds what people decided about tests on the page until trib watch has done it.
type muteDesk struct {
	mu        sync.Mutex
	asks      []engine.MuteAsk
	collected time.Time
}

func (d *muteDesk) open() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Since(d.collected) < collectedWithin
}

func (d *muteDesk) take() []engine.MuteAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.collected = time.Now()
	return append([]engine.MuteAsk{}, d.fresh()...)
}

func (d *muteDesk) fresh() []engine.MuteAsk {
	d.asks = slices.DeleteFunc(d.asks, func(a engine.MuteAsk) bool { return time.Since(a.Time) > engine.AskFresh })
	return d.asks
}

// waiting returns what trib watch hasn't done yet.
func (d *muteDesk) waiting(t *engine.Trib, branch string) (asks []engine.MuteAsk) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.fresh()) == 0 {
		return nil
	}
	all := t.Mutes(branch)
	for _, a := range d.asks {
		if !a.Settled(all) {
			asks = append(asks, a)
		}
	}
	return asks
}

func (d *muteDesk) put(a engine.MuteAsk) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asks = append(slices.DeleteFunc(d.fresh(), a.About), a)
}

// decide takes what somebody decided, if trib watch will do it.
func (d *muteDesk) decide(t *engine.Trib, branch string, tell func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var a engine.MuteAsk
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&a); err != nil {
			http.Error(w, "that isn't about a test", http.StatusBadRequest)
			return
		}
		if !d.open() {
			http.Error(w, "trib watch isn't asking this page which tests to mute", http.StatusConflict)
			return
		}
		a.By, a.Time = askedBy(r), time.Now().UTC().Truncate(time.Second)
		if a.Why = strings.Join(strings.Fields(a.Why), " "); a.Why == "" && !a.Off {
			http.Error(w, "say why, as others see that", http.StatusBadRequest)
			return
		}
		tests, err := t.Tests(branch)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		known := slices.ContainsFunc(tests.Muted, func(n engine.TestNews) bool {
			return a.About(engine.MuteAsk{Check: n.Mute.Check, Group: n.Mute.Group, Name: n.Mute.Name})
		})
		if !known && !a.Off {
			known = slices.ContainsFunc(tests.Random, func(n engine.TestNews) bool {
				return a.About(engine.MuteAsk{Check: n.Check, Group: n.Group, Name: n.Name})
			})
		}
		if !known {
			what := "only tests that fail at random can be muted, and this isn't one"
			if a.Off {
				what = "it isn't muted any more"
			}
			http.Error(w, what, http.StatusConflict)
			return
		}
		d.put(a)
		tell()
		w.WriteHeader(http.StatusAccepted)
	}
}
