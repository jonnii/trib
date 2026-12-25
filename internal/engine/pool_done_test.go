package engine

import (
	"io"
	"testing"
	"time"
)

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
