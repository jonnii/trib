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
