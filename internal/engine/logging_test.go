package engine

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestServiceCheckLogs(t *testing.T) {
	var out bytes.Buffer
	parent := newTrib(Repo{}, nil, ServiceOutput(&out, "watcher"))
	side := newTrib(Repo{}, nil, parent.out)
	job := Job{Kind: "fast", Check: "lint", Commit: "abcdef1234567890"}
	logCheckResult(jobLogger(side.logger, job), string(job.Check), Result{Run: 5 * time.Second, Setup: time.Millisecond, Queue: time.Minute})
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if line, ok := got["line"]; ok {
		t.Errorf("JSON has the line for people: %v", line)
	}
	for key, want := range map[string]any{
		"component": "watcher", "event": "check.completed", "level": "error", "message": "Check failed",
		"stage": "fast", "check": "lint", "commit": job.Commit, "result": "failed",
		"run_ms": 5000.0, "setup_ms": 1.0, "queue_ms": 60000.0,
	} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
}

func TestCheckLinesForPeople(t *testing.T) {
	var out bytes.Buffer
	parent := newTrib(Repo{}, nil, &out)
	side := newTrib(Repo{}, nil, parent.out)
	job := Job{Kind: "fast", Check: "lint", Commit: "abcdef1234567890"}
	logger := jobLogger(side.logger, job)
	logCheckResult(logger, string(job.Check), Result{Passed: true, Run: 5 * time.Second, Setup: time.Millisecond, Queue: time.Minute})
	logger.Error("Could not run check", "event", "check.error") // the command says so itself
	logCheckResult(logger, string(job.Check), Result{Run: time.Second})
	want := "  pass  lint         run 5s, setup 1ms, queue 1m0s\n  FAIL  lint         run 1s, setup 0s, queue 0s\n"
	if out.String() != want {
		t.Errorf("got\n%swant\n%s", &out, want)
	}
}
