package engine

import (
	"io"
	"testing"
	"time"
)

func TestPoolStatusIsIndependentOfWorkerState(t *testing.T) {
	p := newPool(Repo{}, testPassword, io.Discard)
	p.wanted = new(1)
	w := p.register(Offer{Name: "one", Most: 1, Take: map[string]int{Other: 1}}, make(chan attemptID, 1))
	w.running[Other] = 1
	status := p.status()
	if status.Wanted == nil || len(status.Workers) != 1 {
		t.Fatalf("missing worker: %+v", status)
	}
	*status.Wanted = 2
	status.Workers[0].Take[Other] = 2
	status.Workers[0].Running[Other] = 2
	if *p.wanted != 1 || w.Take[Other] != 1 || w.running[Other] != 1 {
		t.Fatal("changing the snapshot changed the pool")
	}
}

func TestPoolStatusHasWhatAWorkerFinished(t *testing.T) {
	p := newPool(Repo{}, testPassword, io.Discard)
	w := p.register(Offer{Name: "one", Most: 1, Take: map[string]int{Other: 1}}, make(chan attemptID, 1))
	for i := range mostDone + 1 {
		w.finished(&task{job: Job{Check: "test", Kind: "fast"}, given: time.Now().Add(-time.Minute)}, i != mostDone)
	}
	done := p.status().Workers[0].Done
	if len(done) != mostDone || done[0].State != CheckStateFailed || done[1].State != CheckStatePassed || done[0].Seconds < 60 {
		t.Fatalf("got %+v", done)
	}
}
