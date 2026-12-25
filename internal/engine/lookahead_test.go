package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdleWorkerPreview(t *testing.T) {
	a, b := shareFixture(t, newSerialFixture(t))
	a.withParts(parts)
	a.git("push", "-q", "origin", "main")
	a.work("next", "web/next", "ok")
	a.handOver()
	q := a.queued().Requests[0]
	pool, addr := pooled(t, b)
	worker(t, a, addr, "fast=1", 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ref, _, err := b.sync(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "worker ready", func() bool {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		for _, w := range pool.workers {
			if w.asks != nil {
				return true
			}
		}
		return false
	})
	l := &lander{Trib: b.Trib, branch: "main", stage: "fast"}
	l.report.Checking = &Verdict{Request: "first"}
	o := &overtaking{lander: l, ask: ctx, runs: map[EvidenceKey]bool{}}
	o.tryPreview(ref, q, nil)
	if o.preview != nil {
		t.Fatal("enabled by default")
	}
	l.lookahead = true
	l.report.With = []RequestID{q.id()}
	o.tryPreview(ref, q, nil)
	if o.preview != nil {
		t.Fatal("duplicated the active batch")
	}
	l.report.With = nil
	trace := filepath.Join(t.TempDir(), "git-trace.json")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	candidate, err := o.with(ref, q, o.runs)
	if err != nil || candidate == nil || candidate.ready() {
		t.Fatalf("expected candidate needing checks, got %+v, error %v", candidate, err)
	}
	o.tryPreview(ref, q, candidate)
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), `"merge-tree","--write-tree"`); n != 1 {
		t.Fatalf("overtake and preview ran merge-tree %d times", n)
	}
	if n := strings.Count(string(data), `"commit-tree","`+candidate.tree+`","-p"`); n != 1 {
		t.Fatalf("overtake and preview ran commit-tree %d times", n)
	}
	if o.preview == nil {
		t.Fatal("no preview")
	}
	o.collectPreview()
	if !o.preview.result.Passed || len(l.history.passed) != 1 {
		t.Fatalf("preview failed: %+v", o.preview.result)
	}
	if ran := a.ran(); ran != "web" {
		t.Fatalf("preview ran %q", ran)
	}
	if _, err := l.next(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if ran := a.ran(); ran != "api" {
		t.Fatalf("expected to reuse web, got %q", ran)
	}
	a.wantLanded("next")
}

func TestPreviewNeverQueues(t *testing.T) {
	pool := newPool(Repo{}, testPassword, io.Discard)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := pool.Run(ctx, Job{Aside: true, Speculative: true}, io.Discard)
	if !errors.Is(err, context.Canceled) || len(pool.waiting) != 0 {
		t.Fatalf("idle-only job queued: %v", err)
	}
}

func TestRealWorkPreemptsPreview(t *testing.T) {
	p := newPool(Repo{}, testPassword, io.Discard)
	w := &poolWorker{Name: "idle", Take: map[string]int{Other: 1}, Most: 1, seen: time.Now(), asks: make(chan attemptID, 1), running: map[string]int{}}
	p.workers[w.Name] = w
	preview := &task{ctx: context.Background(), job: Job{Aside: true, Speculative: true}, ended: make(chan outcome, 1)}
	p.put(preview)
	if preview.worker != w {
		t.Fatal("no preview")
	}
	p.put(&task{ctx: context.Background(), job: Job{Check: "normal"}})
	if preview.worker != nil || len(p.waiting) != 1 || p.waiting[0].job.Check != "normal" {
		t.Fatal("preview did not yield")
	}
	select {
	case <-preview.ended:
	default:
		t.Fatal("preview left pending")
	}
}
