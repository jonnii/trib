package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// timedAnswers are what people wait for when they open the page or something on it. What goes
// on, such as /live, has no time to speak of. Metrics name only these, never an address that
// somebody made up.
var timedAnswers = []string{"page", "status", "events", "history", "away", "releases", "manifest", "tests"}

var answerBounds = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// answerTimes counts how long the page's answers took since trib serve started.
type answerTimes struct {
	mu    sync.Mutex
	times map[string]*histogram
}

func newAnswerTimes() *answerTimes {
	a := &answerTimes{times: map[string]*histogram{}}
	for _, name := range timedAnswers {
		a.times[name] = &histogram{bounds: answerBounds}
	}
	return a
}

// answerAt names what is at a path, or returns nothing if its time doesn't count.
func answerAt(path string) string {
	if isView(path) {
		return "page"
	}
	name, ok := strings.CutSuffix(strings.TrimPrefix(path, "/"), ".json")
	if !ok || name == "page" {
		return ""
	}
	return name
}

func (a *answerTimes) measure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		times := a.times[answerAt(r.URL.Path)]
		if times == nil || r.Method != http.MethodGet {
			h.ServeHTTP(w, r)
			return
		}
		began := time.Now()
		defer func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			times.observe(time.Since(began).Seconds())
		}()
		h.ServeHTTP(w, r)
	})
}

func (a *answerTimes) write(w io.Writer) {
	const name = "answer_seconds"
	fmt.Fprintf(w, "# HELP trib_%s Time to answer each request for the page or what it shows.\n# TYPE trib_%s histogram\n", name, name)
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, answer := range timedAnswers {
		a.times[answer].write(w, name, "answer", answer)
	}
}
