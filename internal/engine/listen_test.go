package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// CheckWaitingListens makes sure that commands that wait hear from the page, and don't ask
// the remote meanwhile.
func CheckWaitingListens(t *testing.T, handler func(context.Context, *Trib, string, string) http.Handler) {
	a, b := twoMachines(t)
	viewer := newTrib(b.repo, b.backend, b.out)
	page := handler(context.Background(), viewer, "main", "")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ChangesPath {
			asked.Add(1)
		}
		page.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.CloseClientConnections)
	a.NewsFrom(srv.URL+"/", "")

	stop := b.watch()
	eventually(t, "main is verified", func() bool { return a.sharedTag() == a.remoteMain() })
	stop()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	work, all := a.hearChanges(ctx, "main", "work"), a.hearChanges(ctx, "main", "")
	hears := func(e *ear) func() bool {
		return func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.hears }
	}
	eventually(t, "both hear", func() bool { return hears(work)() && hears(all)() })
	for _, e := range []*ear{work, all} {
		e.pause(ctx, time.Hour) // for the start
	}

	// This is only about other work.
	a.work("other", "x", "")
	a.handOver()
	stop = b.watch()
	eventually(t, "the other landed", func() bool { return a.landed() == "other" })
	stop()
	all.pause(ctx, time.Hour)
	select {
	case <-work.bell:
		t.Error("heard of other work")
	default:
	}

	// With a page that says so, it doesn't matter that the next look is far away.
	a.work("work", "y", "")
	a.handOver()
	defer b.watch()()
	if err := a.await(ctx, "main", "work", a.git("rev-parse", "HEAD"), time.Hour); err != nil {
		t.Errorf("%v:\n%s", err, a.said())
	}
	if asked.Load() < 3 {
		t.Errorf("only %d listened", asked.Load())
	}
}

// Without a page that answers, commands ask the remote as often as ever.
func TestWaitingGoesOnWithoutAPage(t *testing.T) {
	a, _ := twoMachines(t)
	refuses := httptest.NewServer(http.NotFoundHandler())
	defer refuses.Close()
	for _, page := range []string{"", "http://trib.example.com", refuses.URL, "http://127.0.0.1:1"} {
		a.NewsFrom(page, "")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		e := a.hearChanges(ctx, "main", "work")
		for range 5 {
			e.pause(ctx, 10*time.Millisecond)
		}
		if ctx.Err() != nil {
			t.Errorf("%q: waits too long", page)
		}
		cancel()
	}
	if a.hearChanges(t.Context(), hotfixBranch("production"), "work") != nil {
		t.Error("the page knows nothing about a hotfix's queue")
	}
}
