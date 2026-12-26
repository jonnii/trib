package engine

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// grouping hands over a file on a branch each, and returns who puts them into groups.
func grouping(t *testing.T, settings string, files ...string) (a, b *fixture, g *groups, waiting []Request) {
	a, b = twoMachines(t)
	a.withParts(settings)
	a.git("push", "-q", "origin", "main")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	// The watcher starts with the whole queue already waiting. Publish
	// its branches and request commits together so setup doesn't have
	// to fetch and compare every new branch with all the earlier ones.
	var history fixtureHistory
	push := []string{"push", "-q", "--atomic", "origin"}
	for i, file := range files {
		branch := fmt.Sprintf("work-%d", i)
		work, request := "refs/heads/"+branch, protocol.RequestPrefix("main")+branch
		history.commit(work, "refs/heads/main", "add "+file)
		history.write(file, fmt.Sprint(i))
		history.commit(request, work, "add "+file)
		push = append(push, work, request)
	}
	history.store(a)
	a.git(push...)
	b.git("fetch", "-q", "origin")
	if err := b.repo.fetch(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	g = &groups{lander: &lander{Trib: b.Trib, branch: "main"}, most: 4}
	waiting, err := b.repo.requests("main", b.git("rev-parse", "origin/main"))
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting) != len(files) {
		t.Fatalf("found %d requests, want %d", len(waiting), len(files))
	}
	return a, b, g, waiting
}

func TestFillSkipsConflictsInQueueOrder(t *testing.T) {
	_, b, g, waiting := grouping(t, parts, "web/a", "x", "x", "api/a", "web/b")
	g.batch.limit = 3
	m, left, err := g.fill(merging{lander: g.lander, head: b.git("rev-parse", "origin/main")}, waiting)
	if err != nil || !slices.Equal(batchIDs(m.work), batchIDs([]Request{waiting[0], waiting[1], waiting[3]})) ||
		!slices.Equal(batchIDs(left), batchIDs([]Request{waiting[2], waiting[4]})) {
		t.Fatalf("filled %v, left %v: %v", batchIDs(m.work), batchIDs(left), err)
	}
}

const plain = `checks:
  all: echo all >> LOG; ! find . -name 'broken*' | grep . && ! { test -e clash-a && test -e clash-b; }
stages: [{name: fast, checks: [all]}]
`

func TestGroupsLandAllButWhatIsBroken(t *testing.T) {
	t.Parallel()
	for name, settings := range map[string]string{"all files": plain, "declared": config2(parts)} {
		t.Run(name, func(t *testing.T) {
			var files []string
			for i := range 14 {
				dir := []string{"web/", "api/", ""}[i%3]
				if i == 3 || i == 10 {
					files = append(files, fmt.Sprint(dir, "broken-", i))
				} else {
					files = append(files, fmt.Sprint(dir, "good-", i))
				}
			}
			a, b, _, _ := grouping(t, settings, files...)
			b.together = 4
			stop := b.watch()
			defer stop()
			patiently(t, "the rest lands", func() bool {
				return strings.Count(a.remote("ls-tree", "-r", "--name-only", "main"), "good-") == 12
			})
			patiently(t, "the broken work comes back", func() bool {
				a.git("fetch", "-q", "origin")
				q := a.queued().Requests
				return len(q) == 2 && q[0].State == "returned" && q[1].State == "returned"
			})
			if strings.Contains(a.remote("ls-tree", "-r", "--name-only", "main"), "broken-") {
				t.Error("landed broken work")
			}
			patiently(t, "every run is over", func() bool { return a.openRuns() == "" })
			if open := a.openRuns(); open != "" {
				t.Error(open)
			}
			if t.Failed() {
				t.Log(b.out)
			}
		})
	}
}

// config2 has the checks look for more names than one.
func config2(settings string) string {
	return strings.ReplaceAll(settings, "-name broken", "-name 'broken*'")
}

func TestWorkThatOnlyFailsTogetherLandsOneAfterAnother(t *testing.T) {
	var files []string
	for i := range 40 { // more than fits in a group
		files = append(files, fmt.Sprint("good-", i))
	}
	files[1], files[38] = "clash-a", "clash-b"
	a, b, _, _ := grouping(t, plain, files...)
	b.batchSize = 32
	b.together = 4
	stop := b.watch()
	defer stop()
	patiently(t, "all but one land", func() bool {
		on := a.remote("ls-tree", "-r", "--name-only", "main")
		return strings.Count(on, "good-") == 38 && strings.Contains(on, "clash-")
	})
	patiently(t, "the other one comes back", func() bool {
		a.git("fetch", "-q", "origin")
		q := a.queued().Requests
		return len(q) == 1 && q[0].State == "returned"
	})
	if on := a.remote("ls-tree", "-r", "--name-only", "main"); strings.Contains(on, "clash-a") && strings.Contains(on, "clash-b") {
		t.Error("landed both")
	}
	if t.Failed() {
		t.Log(b.out)
	}
}

func TestAnOutageDoesNotBlameGroups(t *testing.T) {
	var files []string
	for i := range 40 {
		files = append(files, fmt.Sprint("good-", i))
	}
	down := t.TempDir() + "/down"
	a, b, _, _ := grouping(t, strings.Replace(plain, "echo all", "test ! -e "+down+" || exit 1; echo all", 1), files...)
	b.together = 4
	put(t, down, "")
	stop := b.watch()
	defer stop()
	patiently(t, "the line stops", func() bool { a.git("fetch", "-q", "origin"); return a.queued().Stopped != nil })
	for _, q := range a.queued().Requests {
		if q.State == "returned" {
			t.Errorf("blamed %s: %s", q.Branch, q.Why)
		}
	}
	remove(t, down)
	patiently(t, "all of it lands", func() bool {
		return strings.Count(a.remote("ls-tree", "-r", "--name-only", "main"), "good-") == 40
	})
	if t.Failed() {
		t.Log(b.out)
	}
}

func put(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, file string) {
	t.Helper()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
}

// patiently is eventually for what takes many landings.
func patiently(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out waiting until %s", what)
}

func TestAFailureCountsAfterOtherWorkLanded(t *testing.T) {
	_, b, g, waiting := grouping(t, plain, "web/good", "web/broken")
	g.ctx, g.stage, g.done = t.Context(), "fast", make(bell, 1)
	head := b.git("rev-parse", "origin/main")
	m := merging{lander: g.lander, head: head}
	for _, q := range waiting {
		if err := m.add(q); err != nil {
			t.Fatal(err)
		}
	}
	g.history.passed = nil // as if trib had been restarted since
	if err := g.start(m); err != nil {
		t.Fatal(err)
	}
	r := g.running[0]
	<-r.done
	// The tag moves on with the branch, and with it what trib knows about this commit.
	b.git("tag", "-d", "confidence/fast")
	if g.passes(head, r.checks[0]) {
		t.Fatal("this doesn't try anything")
	}
	if err := g.take(r); err != nil {
		t.Fatal(err)
	}
	if g.broken != "" || len(g.split) != 2 {
		t.Errorf("tries %v next, and %q is broken", g.split, g.broken)
	}
}

func TestOrdinaryWorkUsesOneOrderedBatch(t *testing.T) {
	_, b, g, waiting := grouping(t, parts, "web/a", "api/b", "web/c", "api/d")
	head := b.git("rev-parse", "origin/main")
	g.batch.limit = 3
	work, err := g.choose(head, waiting)
	if err != nil || !slices.Equal(batchIDs(work), batchIDs(waiting[:3])) || len(g.running) != 0 {
		t.Fatalf("got %s with %d groups, %v", describe(work), len(g.running), err)
	}
}

func TestSplitsOnlyInvestigateTheFailedCheck(t *testing.T) {
	_, b, g, waiting := grouping(t, parts, "web/first", "web/second", "api/third")
	g.ctx, g.stage, g.done = t.Context(), "fast", make(bell, 1)
	g.ahead = true
	defer g.drop()
	head := b.git("rev-parse", "origin/main")
	g.divide("failed", waiting, waiting[:2], []string{"web"})
	work, err := g.choose(head, waiting)
	if err != nil || !slices.Equal(batchIDs(work), batchIDs(waiting[2:])) || len(g.running) != 2 {
		t.Fatalf("landing %v, running %d: %v", batchIDs(work), len(g.running), err)
	}
	for _, r := range g.running {
		if r.ahead != nil || r.run.From != "failed" || !slices.Equal(names(r.checks), []string{"web"}) {
			t.Fatalf("run %+v checks %v", r.run, names(r.checks))
		}
	}
}

// Passing a split doesn't prove that other checks pass on the new combination.
func TestSplitCannotSkipTheFullLandingGate(t *testing.T) {
	const config = `checks:
  first: test ! -e broken
  second: test -e broken || test ! -e hidden
stages: [{name: fast, checks: [first, second]}]
`
	a, b, _, _ := grouping(t, config, "broken", "hidden", "good")
	b.together = 4
	stop := b.watch()
	defer stop()
	patiently(t, "only good lands", func() bool {
		return strings.Contains(a.remote("ls-tree", "-r", "--name-only", "main"), "good") && len(strings.Fields(a.returned())) == 2
	})
	on := a.remote("ls-tree", "-r", "--name-only", "main")
	if strings.Contains(on, "broken") || strings.Contains(on, "hidden") {
		t.Fatal(on)
	}
}

func TestParallelSplitShrinksTheNextOrdinaryBatch(t *testing.T) {
	_, b, g, waiting := grouping(t, plain, "a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8")
	head := b.git("rev-parse", "origin/main")
	g.divide("original", waiting, waiting, []string{"all"})
	g.divide("nested", waiting[:2], waiting[:2], []string{"all"})
	g.split = nil // the parts have all been dealt with
	g.rejected = true
	g.batch.accept(waiting[4:]) // a cleared part, before the investigation ended
	work, err := g.assemble(head, nil, waiting)
	if err != nil || len(work) != 4 {
		t.Fatalf("took %d, want 4: %v", len(work), err)
	}
	g.batch.accept(work)
	work, err = g.assemble(head, nil, waiting)
	if err != nil || len(work) != 8 {
		t.Fatalf("took %d, want 8: %v", len(work), err)
	}
}
