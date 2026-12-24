package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestEventPrinter(t *testing.T) {
	var out strings.Builder
	events := []engine.Event{
		{N: 1, Kind: engine.WorkStarted, Branch: "one"},
		{N: 2, Kind: engine.WorkStarted, Branch: "two", Time: time.Date(2026, 1, 2, 12, 30, 0, 0, time.Local)},
	}
	printText := eventPrinter(&out, "main", 1, false, false)
	if err := printText(events); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "2026-01-02 12:30:00  started: two\n" {
		t.Fatal(got)
	}
	out.Reset()
	follow := eventPrinter(&out, "main", 0, true, true)
	if err := follow(events); err != nil || out.Len() != 0 {
		t.Fatalf("history: %q, %v", out.String(), err)
	}
	if err := follow([]engine.Event{{N: 3, Kind: engine.WorkGone, Branch: "one"}}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != `{"n":3,"time":"0001-01-01T00:00:00Z","kind":"work-gone","branch":"one"}`+"\n" {
		t.Fatal(got)
	}
}

func TestEmptyEventHistory(t *testing.T) {
	for _, follow := range []bool{false, true} {
		var out strings.Builder
		printEvents := eventPrinter(&out, "main", 50, false, follow)
		if err := printEvents(nil); err != nil {
			t.Fatal(err)
		}
		if follow && out.Len() != 0 || !follow && !strings.Contains(out.String(), "nothing has been written down about main") {
			t.Fatalf("follow=%t: %q", follow, out.String())
		}
	}
}
