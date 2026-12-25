package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestWatcherLogsChecks(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "HEAD")
	var logs bytes.Buffer
	f.logger = serviceLogger(&logs, "watcher")
	check := plannedCheck{name: "lint", kind: "fast", key: "key", Run: "echo diagnostic; exit 1", Files: []string{"trib.yaml"}}
	run := func(want error) map[string]any {
		t.Helper()
		logs.Reset()
		_, err := f.runChecks(t.Context(), head, []plannedCheck{check}, nil)
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		var event map[string]any
		if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
			t.Fatalf("%v: %s", err, logs.String())
		}
		if event["check"] != "lint" || event["stage"] != "fast" || event["commit"] != head {
			t.Fatal(event)
		}
		return event
	}

	failed := run(ErrChecksFailed)
	if failed["event"] != "check.completed" || failed["level"] != "error" || failed["result"] != "failed" || failed["job_commit"] == nil || failed["job_commit"] == head {
		t.Fatal(failed)
	}
	if got := f.said(); !strings.Contains(got, "diagnostic") || strings.Contains(got, "FAIL") {
		t.Fatal(got)
	}
	check.evidence = head
	if skipped := run(nil); skipped["event"] != "check.skipped" || skipped["evidence_commit"] != head {
		t.Fatal(skipped)
	}
	check.evidence = ""
	check.key, check.Run = "other", "true"
	if passed := run(nil); passed["event"] != "check.completed" || passed["result"] != "passed" {
		t.Fatal(passed)
	}
	if reused := run(nil); reused["event"] != "check.skipped" || reused["reason"] != "history" {
		t.Fatal(reused)
	}
}
