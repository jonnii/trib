package engine

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

func TestIdleWorkerPreview(t *testing.T) {
	a, b := twoMachines(t)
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
	l := &lander{Trib: b.Trib, branch: "main"}
	l.report.Checking = &Verdict{Request: "first"}
	o := &overtaking{lander: l, ask: ctx, runs: map[string]bool{}}
	o.tryPreview(ref, q)
	if o.preview != nil {
		t.Fatal("enabled by default")
	}
	l.lookahead = true
	l.report.With = []string{q.id()}
	o.tryPreview(ref, q)
	if o.preview != nil {
		t.Fatal("duplicated the active batch")
	}
	l.report.With = nil
	o.tryPreview(ref, q)
	if o.preview == nil {
		t.Fatal("no preview")
	}
	o.collectPreview()
	if !o.preview.result.Passed || len(l.passed) != 1 {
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
	_, err := pool.Run(ctx, Job{Priority: scheduler.Priority{Aside: true, Speculative: true}}, io.Discard)
	if err != context.Canceled || len(pool.waiting) != 0 {
		t.Fatalf("idle-only job queued: %v", err)
	}
}

func TestRealWorkPreemptsPreview(t *testing.T) {
	p := newPool(Repo{}, testPassword, io.Discard)
	w := &poolWorker{Offer: Offer{Name: "idle", Take: map[string]int{Other: 1}, Most: 1}, seen: time.Now(), asks: make(chan *task, 1), running: map[string]int{}}
	p.workers[w.Name] = w
	preview := &task{ctx: context.Background(), job: Job{Priority: scheduler.Priority{Aside: true, Speculative: true}}, ended: make(chan outcome, 1)}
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
