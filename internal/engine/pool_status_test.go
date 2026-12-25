package engine

import (
	"io"
	"strings"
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

func TestTooManyBatchesForTheWorkers(t *testing.T) {
	var out strings.Builder
	p := newPool(Repo{}, testPassword, &out)
	p.tries(4)
	if s := p.status(); s.Crowded != 0 || out.Len() > 0 {
		t.Errorf("without any workers, nobody knows yet: %+v, %s", s, out.String())
	}
	p.register(Offer{Name: "one", Most: 1, Take: map[string]int{Other: 1}}, make(chan attemptID, 1))
	out.Reset()
	if s := p.status(); s.Crowded != 4 || s.Room != 1 || !strings.Contains(s.String(), "up to 4 batches of work at once, with at most 1 worker,") {
		t.Errorf("%+v\n%s", s, s)
	}
	p.most = 4 // more can come
	p.tries(4)
	if s := p.status(); s.Crowded != 0 || out.Len() > 0 {
		t.Errorf("%+v, %s", s, out.String())
	}
	p.most = 2
	p.tries(4)
	if s := p.status(); s.Room != 2 || !strings.Contains(out.String(), "-groups 2 fits") {
		t.Errorf("%+v, %s", s, out.String())
	}
}
