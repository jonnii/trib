package engine

import (
	"io"
	"testing"
	"testing/synctest"
	"time"
)

func TestLatePollCannotTakeAReassignedJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPool(Repo{}, testPassword, io.Discard)
		offer := Offer{Name: "worker", Take: map[string]int{Other: 1}, Most: 1}
		first := make(chan attemptID, 1)
		task := &task{job: Job{Check: "test"}, ctx: t.Context()}
		p.put(task)
		worker := p.register(offer, first)
		old := <-first
		// Let the first attempt expire before the poll writes its response.
		time.Sleep(p.quiet)
		synctest.Wait()
		next := make(chan attemptID, 1)
		current := p.register(offer, next)
		if sent, ok := p.collect(worker, first, old); ok {
			t.Fatalf("expired poll received %+v", sent)
		}
		sent, ok := p.collect(current, next, "")
		if !ok || sent.ID == string(old) || sent.ID != string(task.id) {
			t.Fatalf("new poll got %+v, want %q", sent, task.id)
		}
		p.free(task)
	})
}

func TestLateCancellationCannotWithdrawNewOffer(t *testing.T) {
	p := newPool(Repo{}, testPassword, io.Discard)
	offer := Offer{Name: "worker", Take: map[string]int{Other: 1}, Most: 1}
	old, next := make(chan attemptID, 1), make(chan attemptID, 1)
	worker := p.register(offer, old)
	p.register(offer, next)
	if _, ok := p.collect(worker, old, ""); ok || worker.asks != next {
		t.Fatal("cancelled the new offer")
	}
}

func TestClosingWorkerWithPendingPollGetsNoNewJob(t *testing.T) {
	p := newPool(Repo{}, testPassword, io.Discard)
	offer := Offer{Name: "closing", Take: map[string]int{Other: 2}, Most: 2}
	p.put(&task{ctx: t.Context(), job: Job{Check: "first"}, ended: make(chan outcome, 1)})
	sent, ok := p.assignment(t.Context(), offer)
	if !ok {
		t.Fatal("first assignment missing")
	}
	id := attemptID(sent.ID)
	_, stop := p.beginReport(id)
	if stop == nil {
		t.Fatal("first report refused")
	}
	defer stop()
	asks := make(chan attemptID, 1)
	w := p.register(offer, asks)
	p.report(id, JobNews{Closing: true})
	p.put(&task{ctx: t.Context(), job: Job{Check: "second"}})
	p.report(id, JobNews{Result: &Result{Passed: true}})
	if second, ok := p.collect(w, asks, ""); ok || len(p.waiting) != 1 {
		t.Fatalf("closing worker got %+v, %d waiting", second, len(p.waiting))
	}
}
