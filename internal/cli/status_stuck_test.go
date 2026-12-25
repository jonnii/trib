package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestStatusSaysThatTribIsStuck(t *testing.T) {
	value := 1200.0
	s := &engine.Snapshot{Branch: "main", Commits: []engine.Commit{{SHA: "abc", Title: "x"}}, Queue: &engine.Queue{Worker: &engine.Worker{State: engine.WorkerStateOnline}},
		Dials: []engine.Dial{{Name: engine.DialLanding, Value: &value, Off: true, Why: "Because."}, {Name: engine.DialReady, Value: &value}}}
	said := func() string {
		var out strings.Builder
		if err := writeStatus(&out, s); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := said(); strings.Count(got, "STUCK") != 1 || !strings.Contains(got, "for 20m0s, though work is in line. Because.\n") {
		t.Errorf("got:\n%s", got)
	}
	s.Dials[0].Off = false
	if got := said(); strings.Contains(got, "STUCK") {
		t.Errorf("got:\n%s", got)
	}
	s.Queue.Worker.State, s.Queue.Worker.Updated = engine.WorkerStateQuiet, time.Now().Add(-5*time.Minute)
	if got := said(); !strings.Contains(got, "STUCK: trib watch") {
		t.Errorf("got:\n%s", got)
	}
}
