package cli

import (
	"context"
	"flag"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestWriteCleanup(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { due := now.Add(d); return &due }
	p := &engine.CleanupPreview{After: "1h0m0s", Branches: []engine.LandedBranch{
		{Branch: "last", Commit: "123456789", Due: at(40 * time.Minute)},
		{Branch: "next", Commit: "23456789a", Due: at(5 * time.Minute)},
		{Branch: "old", Commit: "3456789ab", Due: at(-time.Minute)},
		{Branch: "started", Commit: "456789abc", Kept: "it may be new"},
	}}
	render := func(asJSON bool) string {
		t.Helper()
		var out strings.Builder
		if err := writeCleanup(&out, p, "main", asJSON, now); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	const want = `trib watch -land deletes a branch 1h after its work landed on main. This only shows which.

Due now (1)
  old      3456789a

Due later (2)
  next     23456789  in 5m
  last     12345678  in 40m

Stay, though main has all of them (1)
  started  456789ab  it may be new
`
	if got := render(false); got != want {
		t.Errorf("got:\n%s", got)
	}
	if got := render(true); !strings.Contains(got, `{"branch":"started","commit":"456789abc","kept":"it may be new"}`) {
		t.Error(got)
	}
	p.Off, p.Problem, p.Branches = true, "no answer", nil
	if got := render(false); !strings.Contains(got, "Cleanup is off") || !strings.Contains(got, "may stay: no answer") || !strings.Contains(got, "No branch has landed") {
		t.Error(got)
	}
}

func TestCleanupOnlyPreviews(t *testing.T) {
	err := cleanupCommand(context.Background(), flag.NewFlagSet("cleanup", flag.ContinueOnError), nil)
	if err == nil || !strings.Contains(err.Error(), "-dry-run") {
		t.Errorf("err = %v", err)
	}
}
