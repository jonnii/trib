package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalCheckSlots(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TRIB_LOCAL_JOBS", "1")
	b, err := localBudget()
	if err != nil {
		t.Fatal(err)
	}
	slot, err := b.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer slot.Close()
	dir, err := b.scratch(slot)
	if err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "leftover")
	if err := os.WriteFile(stale, nil, 0600); err != nil {
		t.Fatal(err)
	}
	other, err := localBudget()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		f, err := other.acquire(ctx)
		if f != nil {
			f.Close()
		}
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(LocalChecks(), "1 of 1 running, 1 waiting") {
		if time.Now().After(deadline) {
			t.Fatal(LocalChecks())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatal(err)
	}
	slot.Close()
	if got := LocalChecks(); got != "" {
		t.Fatal(got)
	}
	next, err := other.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if _, err := other.scratch(next); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestLocalCheckSpace(t *testing.T) {
	if checkSpace("disk", 9<<30, 10<<30) == nil || checkSpace("disk", 10<<30, 10<<30) != nil {
		t.Fatal("wrong free space threshold")
	}
	t.Setenv("TRIB_LOCAL_JOBS", "0")
	if _, err := localBudget(); err == nil {
		t.Fatal("accepted zero slots")
	}
}

func TestLocalCheckEnvironment(t *testing.T) {
	a := newSerialFixture(t)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GOMODCACHE", t.TempDir())
	b := &checkBudget{dir: t.TempDir(), slots: 1}
	l := newLocal(a.repo, 1)
	l.budget = b
	var out strings.Builder
	job := Job{Check: "limits", Commit: "HEAD", Command: `echo "$TMPDIR"; test "$TMPDIR" = "$GOTMPDIR" && test "$GOMAXPROCS" -le 2 && test "$GOMODCACHE" = "` + os.Getenv("GOMODCACHE") + `"`}
	res, err := l.Run(t.Context(), job, &out)
	if err != nil || !res.Passed {
		t.Fatal(err, out.String())
	}
	path := strings.TrimSpace(out.String())
	if path == "" || path == os.TempDir() {
		t.Fatal(path)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
