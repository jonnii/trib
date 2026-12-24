package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSkippedRelease(t *testing.T) {
	a, b, staging, _, first := withDeploys(t)
	ctx := context.Background()
	for _, stage := range []string{"fast", "staging", "production"} {
		if err := b.Run(ctx, "main", stage); err != nil {
			t.Fatal(err)
		}
	}
	a.push("skipped")
	skipped := a.git("rev-parse", "main")
	a.push("next")
	next := a.git("rev-parse", "main")
	staging.running.Store(next)
	for _, stage := range []string{"fast", "staging"} {
		if err := b.Run(ctx, "main", stage); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Promote(ctx, PromoteOptions{
		Branch: "main", Stage: "production", Commit: skipped, From: first,
		Wait: WaitOptions{NoWait: true},
	}); err == nil || !strings.Contains(err.Error(), "no recorded pass") {
		t.Fatalf("client: %v", err)
	}
	for _, id := range []string{first, skipped, next} {
		m, err := a.Manifest("origin/main", "production", id)
		if err != nil {
			t.Fatal(err)
		}
		want := VerificationVerified
		if id == skipped {
			want = VerificationSuperseded
		}
		if m.Verification != want || m.Choices[1].Verification != "superseded" || m.Choices[2].Verification != "verified" {
			t.Fatalf("verdict %s: %+v", id, m)
		}
		if (m.Refused != "") != (id == skipped) {
			t.Fatalf("preview %s: %s", id, m.Refused)
		}
	}
	// A request can also reach the watcher without going through the CLI.
	id, err := a.ask(ctx, "production", Ask{Commit: skipped, From: first, Time: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	stop := b.watch()
	defer stop()
	eventually(t, "watcher refuses skipped commit", func() bool {
		p := a.promoted()
		return p.ID == id && p.State == "refused" && strings.Contains(p.Why, "no recorded pass")
	})
}

func TestSkippedEnvironmentRollback(t *testing.T) {
	a, b, staging, production := withEnvironments(t)
	ctx := context.Background()
	run := func(stages ...string) {
		t.Helper()
		for _, stage := range stages {
			if err := b.Run(ctx, "main", stage); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.push("skipped")
	skipped := a.git("rev-parse", "main")
	a.push("staged")
	staged := a.git("rev-parse", "main")
	staging.running.Store(staged)
	run("fast", "staging")
	a.push("newest")
	newest := a.git("rev-parse", "main")
	staging.running.Store(newest)
	production.running.Store(newest)
	run("fast", "staging", "production")

	// A manual deployment skipped staging. It cannot inherit the later pass.
	production.running.Store(skipped)
	run("production")
	if s := a.stage("production"); s.State != "waiting" || !strings.Contains(s.Waiting, "no recorded pass") {
		t.Fatalf("skipped: %+v", s)
	}

	// A rollback to a staged commit still needs its own production check.
	production.running.Store(staged)
	production.sick.Store(true)
	if err := b.Run(ctx, "main", "production"); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("sick rollback: %v", err)
	}
	if s := a.stage("production"); s.State != "failed" {
		t.Fatalf("failed: %+v", s)
	}
	production.sick.Store(false)
	run("production")
	if s := a.stage("production"); s.State != "passed" || s.Tagged != newest || s.Target != staged {
		t.Fatalf("rollback: %+v", s)
	}
}
