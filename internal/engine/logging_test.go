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
	logCheckResult(jobLogger(side.logger, job), Result{Run: 5 * time.Second, Setup: time.Millisecond, Queue: time.Minute})
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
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
