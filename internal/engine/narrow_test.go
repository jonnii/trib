package engine

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// clashBackend has a quick check and a slow one. Both fail for anything called broken, and
// where both halves of a clash are, which git merges without a word.
type clashBackend struct {
	Backend
	repo Repo
	vets *atomic.Int64 // how often the quick one ran to its end
	down func() bool
}

func (b clashBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	took := map[CheckName]time.Duration{"vet": 5 * time.Second, "test": 4 * time.Minute}[job.Check]
	has := func(file string) bool {
		_, err := b.repo.git("cat-file", "-e", job.Commit+":"+file)
		return err == nil
	}
	bad := b.down() || has("broken") || has("clash1") && has("clash2")
	if bad {
		took = min(took, 5*time.Second) // tests that don't compile are quick
	}
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-time.After(took):
	}
	if job.Check == "vet" {
		b.vets.Add(1)
	}
	return Result{Passed: !bad, Run: took, Twice: bad && !job.Once}, nil
}

func clashing(t *testing.T) (a, b *fixture, backend clashBackend, down *bool) {
	a = newFixture(t)
	a.write("trib.yaml", "checks: {vet: vet, test: test}\nstages: [{name: fast, checks: [vet, test]}]\n")
	a.git("commit", "-q", "--amend", "--no-edit")
	a, b = shareFixture(t, a)
	down = new(bool)
	backend = clashBackend{b.backend, b.repo, new(atomic.Int64), func() bool { return *down }}
	b.backend = backend
	return a, b, backend, down
}

// learnTimes has main checked often enough for trib to say how long each check takes.
func learnTimes(t *testing.T, a, b *fixture) {
	t.Helper()
	for i := range 3 {
		a.push(fmt.Sprint("before", i))
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
	}
}

// inTheEnd is eventually for what takes long, though only on the fake clock.
func inTheEnd(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for limit := time.Now().Add(time.Hour); time.Now().Before(limit); time.Sleep(10 * time.Second) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out waiting until %s", what)
}

func TestSuspectPositionsKeepMergeOrder(t *testing.T) {
	work := []Request{{SHA: "a"}, {SHA: "b"}, {SHA: "c"}, {SHA: "d"}}
	if got := suspectPositions(work, []Request{work[1], work[3]}); !slices.Equal(got, []int{1, 3}) {
		t.Fatalf("positions among the original merges: %v", got)
	}
	if got := suspectPositions(work, nil); !slices.Equal(got, []int{0, 1, 2, 3}) {
		t.Fatalf("no input differences should leave every merge in play: %v", got)
	}
}

func TestAQuickCheckFindsWhatToHandBack(t *testing.T) {
	quickCheckFinds(t, 1, false)
}

func TestAQuickCheckFindsWhatToHandBackFromGroups(t *testing.T) {
	quickCheckFinds(t, 4, true) // as in production
}

func quickCheckFinds(t *testing.T, together int, ahead bool) {
	for _, tc := range []struct {
		name, back, landed string
		files              []string
	}{
		{"a clash in the middle", "w5", "w1 w2 w3 w4 w6 w7 w8", []string{"1", "clash1", "3", "4", "clash2", "6", "7", "8"}},
		{"the first one", "w1", "w2 w3 w4 w5", []string{"broken", "2", "3", "4", "5"}},
		{"two of them", "w2 w5", "w1 w3 w4 w6", []string{"1", "broken", "clash1", "4", "clash2", "6"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, _, _ := clashing(t)
			b.together, b.ahead = together, ahead
			onFakeClock(t, func(t *testing.T) {
				learnTimes(t, a, b)
				for i, file := range tc.files {
					a.work(fmt.Sprint("w", i+1), file, "")
					a.handOver()
				}
				began := time.Now()
				stop := b.watchEvery(5 * time.Second)
				inTheEnd(t, "the rest lands", func() bool { return a.landed() == tc.landed })
				// The slow check runs through for that once, and for nothing before it.
				if took := time.Since(began); took > 6*time.Minute {
					t.Errorf("took %s:\n%s", took, b.out)
				}
				inTheEnd(t, "what is to blame comes back", func() bool { return a.returned() == tc.back })
				stop()
				if open := a.openRuns(); open != "" {
					t.Error(open)
				}
			}, a, b)
		})
	}
}

// If the check fails whatever trib tries, the environment may be to blame, and then nobody
// gets work handed back.
func TestAnOutageIsNotTakenForACulprit(t *testing.T) {
	for _, together := range []int{1, 4} {
		t.Run(fmt.Sprint(together), func(t *testing.T) { outageWithAQuickCheck(t, together) })
	}
}

func outageWithAQuickCheck(t *testing.T, together int) {
	a, b, backend, down := clashing(t)
	b.together, b.ahead = together, together > 1
	onFakeClock(t, func(t *testing.T) {
		learnTimes(t, a, b)
		for i := range 8 {
			a.work(fmt.Sprint("w", i+1), fmt.Sprint(i), "")
			a.handOver()
		}
		*down = true
		backend.vets.Store(0)
		stop := b.watchEvery(5 * time.Second)
		inTheEnd(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		if n := backend.vets.Load(); n > 20 {
			t.Errorf("ran the quick check %d times to find that out", n)
		}
		*down = false
		inTheEnd(t, "all of it lands", func() bool { return len(a.queued().Landed) == 8 })
		stop()
		if strings.Contains(b.out.String(), "handed back") {
			t.Errorf("handed back:\n%s", b.out)
		}
	}, a, b)
}

func (f *fixture) returned() string {
	f.t.Helper()
	var names []string
	for _, q := range f.queued().Requests {
		if q.State == QueueStateReturned {
			names = append(names, q.Branch)
		}
	}
	return strings.Join(names, " ")
}

func TestOnlyAMuchQuickerCheckIsWorthSearchingWith(t *testing.T) {
	check := func(typical float64) plannedCheck { return plannedCheck{typical: typical} }
	for _, tc := range []struct {
		typical, longest float64
		want             bool
	}{{5, 200, true}, {29, 200, true}, {31, 200, false}, {5, 12, false}, {0, 200, false}} {
		c := check(tc.typical)
		if got := pinpoints(c, []plannedCheck{c, check(tc.longest)}); got != tc.want {
			t.Errorf("%v among %v: %t", tc.typical, tc.longest, got)
		}
	}
}
