package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

func TestWorkers(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "--quiet", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Chdir(dir)
	t.Setenv(commandVariable, "sleep 60")
	ctx := context.Background()
	file := func(n string) string { return filepath.Join(dir, ".git", "trib-workers", n+".pid") }
	ask := func(want int) {
		t.Helper()
		if a, err := workers(ctx, adapter.WorkersRequest{Want: want}); err != nil || a.Have != want {
			t.Fatalf("%+v, %v", a, err)
		}
	}
	t.Cleanup(func() { ask(0) })
	gone := func(pid int) bool {
		// They are this process's children here, so somebody has to notice that they ended.
		syscall.Wait4(pid, nil, syscall.WNOHANG, nil)
		return started(ctx, pid) == ""
	}

	ask(2)
	first, second := running(ctx, file("0")), running(ctx, file("1"))
	if first == 0 || second == 0 {
		t.Fatal("they don't run")
	}
	ask(2)
	if running(ctx, file("0")) != first || running(ctx, file("1")) != second {
		t.Error("it started others for the same number")
	}

	syscall.Kill(first, syscall.SIGKILL)
	for start := time.Now(); !gone(first) && time.Since(start) < 10*time.Second; time.Sleep(10 * time.Millisecond) {
	}
	ask(2)
	if now := running(ctx, file("0")); now == 0 || now == first {
		t.Error("it didn't replace the one that ended")
	}

	ask(1)
	for start := time.Now(); !gone(second); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the second one goes on")
		}
	}
	if running(ctx, file("0")) == 0 {
		t.Error("it stopped the wrong one")
	}
	if _, err := os.Stat(file("1")); err == nil {
		t.Error("it still thinks that there are two")
	}
}
