package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Exercise a real remote and the forge adapter at the boundary between two
// watchers. Replay any schedule with -run TestStackitSimulation -sim.seed N.
func TestStackitSimulation(t *testing.T) {
	seeds := []uint64{1, 2, 3, 4, 5, 6}
	if *simSeed != 0 {
		seeds = []uint64{*simSeed}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			a, b, p, pulls := preparedStack(t)
			ctx := context.Background()
			c := stackCandidate{stackRevision{p.branch(), pulls[2].Head}, 3, pulls[2].URL}
			a.git("push", "-q", "origin", c.SHA+":refs/pull/3/head")
			a.git("switch", "-q", "main")
			if _, _, err := a.sync(ctx, "main"); err != nil {
				t.Fatal(err)
			}
			if err := a.submitStack(ctx, "main", "one release", c); err != nil {
				t.Fatal(err)
			}
			b.stackReviews(pulls)
			b.mustTick()
			a.wantState("held", "whole stack")
			approve := func() {
				if seed%2 == 0 {
					pulls[2].Reviews = approved(c.SHA)
				} else {
					for i := range p.Members {
						pulls[i].Reviews = approved(pulls[i].Head)
					}
				}
				b.stackReviews(pulls)
			}
			approve()
			conflict := seed%3 == 0
			revoke := seed%3 == 1
			move := func() {
				file := "alongside"
				if conflict {
					file = "one/other"
				}
				a.write(file, "concurrent work")
				a.git("commit", "-qm", "trunk moves")
				a.git("push", "-q", "origin", "main")
			}
			before := seed%2 == 0
			t.Logf("seed %d: before=%v conflict=%v revoke=%v", seed, before, conflict, revoke)
			if before {
				move()
			}
			original := b.backend
			var once sync.Once
			b.backend = raceBackend{original, func() {
				once.Do(func() {
					if !before {
						move()
					}
					if revoke {
						for i := range pulls {
							pulls[i].Reviews = nil
						}
						b.stackReviews(pulls)
					}
				})
			}}
			b.mustTick()
			b.backend = original
			// Each tick constructs a new watcher from the shared queue report.
			b.mustTick()
			if conflict || revoke {
				if a.remoteMain() != a.git("rev-parse", "main") {
					t.Fatal("stale stack reached main")
				}
				if conflict {
					a.wantState("returned", "conflicts with main")
					return
				}
				a.wantState("held", "whole stack")
				approve()
				b.mustTick()
			}
			head := a.remoteMain()
			a.git("fetch", "-q", "origin")
			for _, sha := range []string{"main", c.SHA, p.Members[0].SHA, p.Members[1].SHA} {
				a.git("merge-base", "--is-ancestor", sha, head)
			}
			if got := a.git("rev-list", "--first-parent", "--count", "main.."+head); got != "1" {
				t.Fatalf("expected one landing, got %s", got)
			}
			// Simulate losing the finalizer after the merge. The replacement clone
			// must never prepare or submit again, even if the utility branch vanished.
			a.git("push", "-q", "origin", ":refs/heads/"+c.Branch)
			dir := t.TempDir()
			tool := filepath.Join(dir, "stackit")
			script := fmt.Sprintf(`#!/bin/sh
[ "$*" = "merge finalize --pr 3 --head %s --yes --no-interactive --json" ] || exit 9
if [ ! -f "$0.done" ]; then touch "$0.done"; exit 1; fi
echo '{"version":1,"state":"finalized","consolidation":{"pr":3,"sha":"%s","branch":"%s"}}'
`, c.SHA, c.SHA, c.Branch)
			if err := os.WriteFile(tool, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			if err := (stackClient{a.Trib, tool}).resume(ctx, "main", 3, time.Second, time.Millisecond); err == nil || !strings.Contains(err.Error(), "incomplete") {
				t.Fatalf("interruption: %v", err)
			}
			if err := (stackClient{b.Trib, tool}).resume(ctx, "main", 3, time.Second, time.Millisecond); err != nil {
				t.Fatal(err)
			}
			if a.remoteMain() != head {
				t.Fatal("cleanup moved main")
			}
		})
	}
}
