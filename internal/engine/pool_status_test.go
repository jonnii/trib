package engine

import (
	"io"
	"testing"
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
