package server

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

func TestPageCache(t *testing.T) {
	tr, git := pageRepo(t)
	git("commit", "-m", "initial")
	git("branch", "preview")
	cache := pageCache{trib: tr, branch: "preview"}
	ctx := t.Context()
	first := cache.current(ctx, refreshEvery)
	if first.Problem != "" || first.Snapshot == nil {
		t.Fatalf("initial status: %+v", first)
	}
	before, err := cache.history(ctx)
	if err != nil {
		t.Fatal(err)
	}

	git("branch", "-d", "preview")
	stale := cache.current(ctx, 0)
	if stale.Problem == "" || stale.Snapshot != first.Snapshot {
		t.Fatalf("lost the last good snapshot: %+v", stale)
	}
	git("commit", "--allow-empty", "-m", "next", "-m", "Trib-Landed: work request=abc waited=15s")
	git("branch", "preview")
	if got := cache.current(ctx, healthEvery); got.Problem != stale.Problem {
		t.Fatalf("retried too soon: %+v", got)
	}

	// All viewers share one refresh after the failed read expires.
	cache.last = time.Time{}
	var viewers [8]pageStatus
	var wg sync.WaitGroup
	for i := range viewers {
		wg.Go(func() { viewers[i] = cache.current(ctx, refreshEvery) })
	}
	wg.Wait()
	for _, got := range viewers {
		if got.Problem != "" || got.Snapshot == nil || got.Snapshot != viewers[0].Snapshot || got.Commits[0].SHA == first.Commits[0].SHA {
			t.Fatalf("unexpected status on recovery: %+v", got)
		}
	}
	if after, err := cache.history(ctx); err != nil || bytes.Equal(before, after) {
		t.Fatalf("history after landing: %s, %v", after, err)
	}
}

// Nobody waits for the remote as long as the page knows how things were a moment ago.
func TestPageAnswersBeforeTheRemoteDoes(t *testing.T) {
	tr, git := pageRepo(t)
	git("commit", "-m", "initial")
	cache := pageCache{trib: tr, branch: "main"}
	ctx := t.Context()
	first := cache.soon(ctx)
	if first.Problem != "" || first.Snapshot == nil {
		t.Fatalf("initial status: %+v", first)
	}
	git("commit", "--allow-empty", "-m", "next")
	cache.last = time.Now().Add(-refreshEvery)
	cache.reading.Lock() // somebody waits for the remote
	if got := cache.soon(ctx); got.Snapshot != first.Snapshot {
		t.Errorf("got %+v", got)
	}
	cache.reading.Unlock()
	if got := cache.soon(ctx); got.Snapshot != first.Snapshot {
		t.Errorf("got %+v", got)
	}
	cache.reading.Lock()   // when the look for news is over
	cache.reading.Unlock() //nolint:staticcheck // it only waits
	if got, _ := cache.known(); got.Snapshot == nil || got.Commits[0].Title != "next" {
		t.Errorf("didn't look for news: %+v", got)
	}

	git("commit", "--allow-empty", "-m", "much later")
	cache.last = time.Now().Add(-answerWithin)
	if got := cache.soon(ctx); got.Commits[0].Title != "much later" {
		t.Errorf("showed %q, which is from some time ago", got.Commits[0].Title)
	}
}
