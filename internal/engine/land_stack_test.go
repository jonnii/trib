package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStackitClient(t *testing.T) {
	for _, action := range []string{"abort", "finalize"} {
		t.Run(action, func(t *testing.T) {
			a, b, p, pulls := preparedStack(t)
			ctx := context.Background()
			c := stackCandidate{stackRevision{p.branch(), pulls[2].Head}, 3, pulls[2].URL}
			response := func(state string) string {
				data, _ := json.Marshal(stackResult{preparation: p, State: state, Consolidation: c})
				return string(data)
			}
			dir := t.TempDir()
			client := stackClient{a.Trib, filepath.Join(dir, "stackit")}
			script := fmt.Sprintf(`#!/bin/sh
cd '%s'
echo "$*" >>calls
case "$*" in
 "merge ship --prepare-only --branch top --dry-run --no-interactive --json") echo '%s';;
 "merge ship --prepare-only --branch top --yes --no-interactive --json") echo '%s';;
 "merge %s --pr 3 --head %s --yes --no-interactive --json")
 if [ ! -f retry ]; then touch retry; exit 1; fi
 echo '%s';;
 *) exit 2;;
esac
`, dir, response("planned"), response("prepared"), action, c.SHA, response(map[string]string{"abort": "aborted", "finalize": "finalized"}[action]))
			if err := os.WriteFile(client.executable, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			run := func(preview, abort bool) error {
				return client.landStack(ctx, "main", "", false, preview, abort, 0, time.Millisecond)
			}
			if err := run(false, false); err == nil || !strings.Contains(err.Error(), stackCapability) {
				t.Fatalf("missing capability: %v", err)
			}
			if err := run(true, false); err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(Worker{Capabilities: []string{stackCapability}, Updated: time.Now()})
			if err := b.repo.publish(ctx, workerRefs+"main", string(data), true); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := run(false, false); err != nil {
					t.Fatal(err)
				}
			}
			// Another clone has no local preparation. Only the exact pull ref
			// and request together authorize waiting for this landing.
			other := stackClient{b.Trib, client.executable}
			a.git("push", "-q", "origin", c.SHA+":refs/pull/3/head", c.SHA+":refs/pull/4/head")
			if err := other.resume(ctx, "main", 4, time.Second, time.Millisecond); err == nil || !strings.Contains(err.Error(), "different Stackit PR") {
				t.Fatalf("wrong PR: %v", err)
			}
			if err := other.resume(ctx, "main", 3, 200*time.Millisecond, time.Millisecond); err != ErrWaiting {
				t.Fatalf("resume: %v", err)
			}
			abort := action == "abort"
			if !abort {
				pulls[2].Reviews = approved(c.SHA)
				b.stackReviews(pulls)
				b.mustTick()
				a.wantLanded(c.Branch)
				if err := run(false, true); err == nil || !strings.Contains(err.Error(), "already landed") {
					t.Fatalf("late abort: %v", err)
				}
			}
			if err := run(false, abort); err == nil || !strings.Contains(err.Error(), "incomplete") {
				t.Fatalf("cleanup failure: %v", err)
			}
			retry := func() error {
				if abort {
					return run(false, true)
				}
				return other.resume(ctx, "main", 3, 0, time.Millisecond)
			}
			if err := retry(); err != nil {
				t.Fatal(err)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil || strings.Count(string(calls), "--dry-run") != 2 || strings.Count(string(calls), "top --yes") != 1 || strings.Count(string(calls), "merge "+action) != 2 {
				t.Fatalf("calls: %s %v", calls, err)
			}
			if abort {
				if err := other.resume(ctx, "main", 3, time.Second, time.Millisecond); err == nil || !strings.Contains(err.Error(), "neither queued nor landed") {
					t.Fatalf("withdrawn: %v", err)
				}
				b.stackReviews(pulls)
				b.mustTick()
				if a.remoteMain() != p.Base.SHA || a.git("ls-remote", "origin", requestPrefix("main")+c.Branch) != "" {
					t.Fatal("withdrawal left a request or landed")
				}
			}
		})
	}
}
