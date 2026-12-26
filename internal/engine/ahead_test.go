package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gated has main checked by something that waits until open is called, but for commits
// without any work. Two workers take one check each.
func gated(t *testing.T) (a, b *fixture, open func()) {
	a, b = twoMachines(t)
	gate := filepath.Join(t.TempDir(), "open")
	a.write("trib.yaml", fmt.Sprintf("checks:\n  good: if ls add-* >/dev/null 2>&1; then while ! test -e %s; do sleep 0.02; done; fi; echo $(ls) >> %s; ! ls | grep broken\nstages:\n  - {name: fast, checks: [good]}\n", gate, a.log))
	a.git("commit", "-q", "-am", "wait")
	a.git("push", "-q", "origin", "main")
	_, address := pooled(t, b)
	worker(t, a, address, "fast=1,other=1", 1)
	worker(t, a, address, "fast=1,other=1", 1)
	b.ahead = true
	b.aheadMin = 1
	return a, b, func() {
		if err := os.WriteFile(gate, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *fixture) waitsAhead(branch string) func() bool {
	return func() bool {
		for _, q := range f.queued().Requests {
			if q.Branch == branch {
				return q.Ahead == 1
			}
		}
		return false
	}
}

func TestTheNextBatchIsTriedAheadOfItsTurn(t *testing.T) {
	a, b, open := gated(t)
	b.together = 4 // extra slots must not start a competing batch
	stop := b.watch()
	defer stop()
	eventually(t, "main is verified", func() bool { return b.verified("fast") })
	a.work("one", "add-one", "")
	a.handOver()
	patiently(t, "one is checked", func() bool { return len(a.queued().Requests) == 1 && a.queued().Requests[0].State == "checking" })
	a.work("two", "add-two", "")
	a.handOver()
	patiently(t, "two is tried on top of it", a.waitsAhead("two"))
	open()
	patiently(t, "both land", func() bool { return a.landed() == "one two" })
	if runs, _ := os.ReadFile(a.log); strings.Count(string(runs), "add-one add-two") != 1 || strings.Count(string(runs), "\n") != 3 {
		t.Errorf("the checks ran on:\n%s%s", runs, b.said())
	}
}

func TestWorkTriedAheadOfItsTurnStartsAgainIfTheOtherFails(t *testing.T) {
	a, b, open := gated(t)
	stop := b.watch()
	defer stop()
	eventually(t, "main is verified", func() bool { return b.verified("fast") })
	a.work("one", "add-broken", "")
	a.handOver()
	patiently(t, "one is checked", func() bool { return len(a.queued().Requests) == 1 && a.queued().Requests[0].State == "checking" })
	a.work("two", "add-two", "")
	a.handOver()
	patiently(t, "two is tried on top of it", a.waitsAhead("two"))
	open()
	patiently(t, "two lands", func() bool { return strings.Contains(a.landed(), "two") })
	patiently(t, "one is handed back", func() bool { q := a.queued().Requests; return len(q) == 1 && q[0].State == "returned" })
	if files := a.remote("ls-tree", "-r", "--name-only", "main"); strings.Contains(files, "broken") {
		t.Errorf("main has %s", files)
	}
	if !strings.Contains(b.said(), "gave up on") {
		t.Error("it didn't give up on what it tried on top of that")
	}
}

func TestOnlyPromisingWorkGoesAhead(t *testing.T) {
	g := &groups{}
	if !g.promising() {
		t.Error("nothing failed yet")
	}
	for i, want := range []bool{false, false, false, true, true} {
		g.record(i > 0)
		if g.promising() != want {
			t.Errorf("after %v: %v", g.recent, g.promising())
		}
	}
}

func TestAJobInAHurryGoesFirst(t *testing.T) {
	_, b := twoMachines(t)
	p, _ := pooled(t, b)
	turn := make(chan struct{})
	job := b.unpushed("true", "fast")
	job.Aside, job.Hurry = true, turn
	go p.Run(t.Context(), job, b.out)
	aside := func() (n int) {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, w := range p.waiting {
			if w.job.Aside {
				n++
			}
		}
		return n + 10*len(p.waiting)
	}
	eventually(t, "it waits aside", func() bool { return aside() == 11 })
	close(turn)
	eventually(t, "it is as urgent as others", func() bool { return aside() == 10 })
}

func TestAheadThreshold(t *testing.T) {
	g := &groups{lander: &lander{Trib: &Trib{}}}
	if got := g.threshold(); got != 6 {
		t.Fatal(got)
	}
	for _, size := range []int{1, 10, 8, 9} {
		g.rememberSize(size)
	}
	if got := g.threshold(); got != 9 {
		t.Fatal(got)
	}
	for range 20 {
		g.rememberSize(2)
	}
	if len(g.landedSizes) != 20 || g.threshold() != 6 {
		t.Fatal(g.landedSizes)
	}
	g.aheadMin = 1
	if got := g.threshold(); got != 2 {
		t.Fatal(got)
	}
}

func TestAheadWaitsForEnoughWorkButLandingDoesNot(t *testing.T) {
	a, b, open := gated(t)
	b.aheadMin = 2
	b.batchSize = 2
	b.together = 4
	stop := b.watch()
	defer stop()
	eventually(t, "main is verified", func() bool { return b.verified("fast") })
	a.work("one", "add-one", "")
	a.handOver()
	patiently(t, "one starts alone", func() bool {
		queue := a.queued()
		q := queue.Requests
		return queue.Together == 2 && len(q) == 1 && q[0].State == "checking" && q[0].Among == 0
	})
	a.work("two", "add-two", "")
	a.handOver()
	patiently(t, "second is queued", func() bool { q := a.queued().Requests; return len(q) == 2 && q[1].Ahead == 0 })
	a.work("three", "add-three", "")
	a.handOver()
	patiently(t, "two and three run on top of one", func() bool { return a.waitsAhead("two")() && a.waitsAhead("three")() })
	open()
	patiently(t, "all land", func() bool { landed := a.landed(); return landed == "one two three" || landed == "one three two" })
}
