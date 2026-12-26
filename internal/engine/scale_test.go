package engine

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jonnii/trib/adapter"
)

func TestHowManyWorkers(t *testing.T) {
	now := time.Now()
	s := scaler{Scale: Scale{1, 4}}
	for i, step := range []struct {
		after time.Duration
		load  load
		want  int
	}{
		{0, load{}, 1},
		{time.Minute, load{workers: 1, each: 2, busy: 1}, 1},
		{time.Minute, load{workers: 1, each: 2, busy: 1, waiting: 3}, 3},
		{time.Minute, load{workers: 1, each: 2, busy: 1, waiting: 5}, 3}, // the others are still starting
		{time.Minute, load{workers: 3, each: 2, busy: 3, waiting: 9}, 4},
		{time.Minute, load{workers: 4, each: 2, busy: 1}, 4}, // which one would go?
		{4 * time.Minute, load{workers: 4, each: 2}, 4},
		{2 * time.Minute, load{workers: 4, each: 2}, 1},
		{time.Hour, load{workers: 1, each: 2}, 1},
	} {
		now = now.Add(step.after)
		if got := s.decide(now, step.load); got != step.want {
			t.Errorf("step %d: wants %d, not %d", i, got, step.want)
		}
	}

	none := scaler{Scale: Scale{0, 2}}
	if got := none.decide(now, load{}); got != 0 {
		t.Errorf("wants %d with nothing to do", got)
	}
	if got := none.decide(now, load{aside: true}); got != 1 {
		t.Errorf("wants %d for what nobody waits for", got)
	}

	// A question about an environment comes back every minute. It keeps one worker, and not more.
	asked := scaler{Scale: Scale{0, 4}, want: 3}
	for i := range 20 {
		now = now.Add(30 * time.Second)
		if got, want := asked.decide(now, load{workers: 3, asks: i%2 == 0}), 3; i < 10 && got != want || i > 10 && got != 1 {
			t.Errorf("wants %d after %d rounds of questions", got, i)
		}
	}
	if got := asked.decide(now.Add(scaleIdle*2), load{workers: 1}); got != 0 {
		t.Errorf("wants %d once nobody asks", got)
	}
}

func TestSustainedSpareWorkers(t *testing.T) {
	now := time.Now()
	s := scaler{Scale: Scale{1, 4}, want: 4, canDrain: true}
	check := func(after time.Duration, l load, want int) {
		t.Helper()
		now = now.Add(after)
		if got := s.decide(now, l); got != want {
			t.Fatalf("with %+v got %d workers, want %d", l, got, want)
		}
	}
	light := load{workers: 4, busy: 1}
	check(0, light, 4)
	for _, burst := range []load{
		{workers: 4, busy: 3},
		{workers: 4, pending: true},
		{workers: 4, aside: true},
		{workers: 4, waiting: 1},
		{workers: 3, busy: 1},
		{workers: 6, busy: 1},
	} {
		check(scaleIdle, burst, 4)
		check(scaleEvery, light, 4)
	}
	check(scaleIdle-scaleEvery, light, 4)
	check(scaleEvery, load{workers: 4, busy: 2}, 2)
	check(scaleIdle, load{workers: 2, busy: 1, draining: true}, 2)
	check(scaleEvery, load{workers: 2, busy: 1}, 2)
	check(scaleIdle, load{workers: 2, busy: 1}, 1)
	check(scaleIdle, load{workers: 1, busy: 1}, 1)
	check(scaleEvery, load{workers: 1, busy: 1, waiting: 3}, 4)
}

func TestScaleDownLimits(t *testing.T) {
	for _, tc := range []struct {
		minimum, workers, busy int
		drain                  bool
		want                   int
	}{
		{1, 4, 1, false, 4}, // the adapter might kill the busy worker
		{1, 4, 0, true, 1},  // fully idle
		{3, 4, 1, true, 3},
		{0, 3, 1, true, 2},
		{0, 1, 1, true, 1},
		{0, 1, 0, true, 0},
	} {
		s := scaler{Scale: Scale{tc.minimum, tc.workers}, want: tc.workers, canDrain: tc.drain}
		l := load{workers: tc.workers, busy: tc.busy}
		now := time.Now()
		s.decide(now, l)
		if got := s.decide(now.Add(scaleIdle), l); got != tc.want {
			t.Errorf("%+v gave %d", tc, got)
		}
	}
}

func TestScaleWhileChecksRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := newPool(Repo{}, testPassword, &bytes.Buffer{})
		for _, name := range []string{"a", "b", "c", "d"} {
			p.workers[name] = &poolWorker{Name: name, Most: 2, Take: map[string]int{Other: 2}, seen: time.Now().Add(time.Hour)}
		}
		p.workers["a"].busy = 2
		p.waiting = []*task{{queued: time.Now()}}
		if l := p.load(); l.busy != 1 || !l.pending || l.waiting != 0 {
			t.Fatalf("two checks on one worker and a new arrival: %+v", l)
		}
		p.waiting = nil
		p.workers["a"].closing = true
		if l := p.load(); !l.draining || l.workers != 3 {
			t.Fatalf("one worker still draining: %+v", l)
		}
		p.workers["a"].closing = false
		start := time.Now()
		go p.keep(ctx, Scale{1, 4}, func(want int) (adapter.WorkersAnswer, error) {
			if want == 1 {
				return adapter.WorkersAnswer{Have: 2, Why: "deploying"}, nil
			}
			return adapter.WorkersAnswer{Have: want, CanDrain: time.Since(start) >= scaleIdle}, nil
		})
		time.Sleep(2 * scaleIdle)
		if got := *p.status().Wanted; got != 4 {
			t.Fatalf("asked for %d before five minutes with draining", got)
		}
		time.Sleep(time.Minute)
		if got := *p.status().Wanted; got != 2 {
			t.Fatalf("asked for %d after five minutes with draining", got)
		}
		p.mu.Lock()
		delete(p.workers, "c")
		delete(p.workers, "d")
		p.mu.Unlock()
		time.Sleep(scaleIdle + time.Minute)
		if got := *p.status().Wanted; got != 2 {
			t.Fatalf("kept asking for %d after a refused reduction", got)
		}
	})
}

// Workers that do nothing but connect come and go as an adapter says.
func TestWorkersComeAndGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		p := newPool(Repo{}, testPassword, &bytes.Buffer{})
		var asked []int
		here := map[string]bool{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			p.keep(ctx, Scale{0, 3}, func(want int) (adapter.WorkersAnswer, error) {
				if len(asked) == 0 || asked[len(asked)-1] != want {
					asked = append(asked, want)
				}
				if len(asked) == 2 && len(here) == 0 {
					here["late"] = true
					return adapter.WorkersAnswer{}, errors.New("not now") // it asks again
				}
				p.mu.Lock()
				defer p.mu.Unlock()
				clear(p.workers)
				for i := range want {
					name := string(rune('a' + i))
					p.workers[name] = &poolWorker{Name: name, Take: map[string]int{Other: 1}, Most: 1,
						seen: time.Now().Add(24 * time.Hour), running: map[string]int{}}
				}
				return adapter.WorkersAnswer{Have: want}, nil
			})
		}()
		time.Sleep(2 * time.Minute)
		p.mu.Lock()
		for range 2 {
			p.put(&task{job: Job{Check: "c", Kind: "fast"}, ctx: ctx, queued: time.Now()})
		}
		p.mu.Unlock()
		time.Sleep(2 * time.Minute)
		if s := p.status(); len(s.Workers) != 3 || *s.Wanted != 3 {
			t.Errorf("%d workers, wants %d", len(s.Workers), *s.Wanted)
		}
		p.mu.Lock()
		p.waiting = nil
		p.mu.Unlock()
		time.Sleep(10 * time.Minute)
		if s := p.status(); len(s.Workers) != 0 {
			t.Errorf("%d workers stay with nothing to do", len(s.Workers))
		}
		cancel()
		<-done
		if !slices.Equal(asked, []int{0, 2, 3, 0}) {
			t.Errorf("it asked for %v", asked)
		}
	})
}

// After a restart, workers stay with the last trib watch until that is gone.
func TestWorkersFromBeforeStay(t *testing.T) {
	for _, late := range []time.Duration{time.Second, 14 * time.Second, 25 * time.Second, 50 * time.Second} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			p := newPool(Repo{}, testPassword, &bytes.Buffer{})
			var asked []int
			done := make(chan struct{})
			go func() {
				defer close(done)
				p.keep(ctx, Scale{1, 3}, func(want int) (adapter.WorkersAnswer, error) {
					asked = append(asked, want)
					return adapter.WorkersAnswer{Have: want}, nil
				})
			}()
			for i, name := range []string{"a", "b"} {
				time.Sleep(late - time.Duration(i)*(late-time.Second)) // the second one a second later
				p.mu.Lock()
				p.workers[name] = &poolWorker{Name: name, Take: map[string]int{Other: 1}, Most: 1,
					seen: time.Now().Add(24 * time.Hour), running: map[string]int{}}
				p.mu.Unlock()
			}
			time.Sleep(3 * time.Minute)
			cancel()
			<-done
			if len(asked) == 0 || slices.Min(asked) != 2 || slices.Max(asked) != 2 {
				t.Errorf("after %v it asked for %v, and not only 2", late, asked)
			}
		})
	}
}

func TestParseScale(t *testing.T) {
	if s, err := ParseScale("0-4"); err != nil || s != (Scale{0, 4}) {
		t.Errorf("got %v, %v", s, err)
	}
	for _, bad := range []string{"", "3", "4-1", "0-0", "a-b", "-1-2"} {
		if _, err := ParseScale(bad); err == nil {
			t.Errorf("%q will do", bad)
		}
	}
}

func TestScalingStopsBeforeWatchReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		finished := make(chan struct{})
		pool := &Pool{scale: func(ctx context.Context) {
			<-ctx.Done()
			time.Sleep(time.Second)
			close(finished)
		}}
		stop := pool.startScaling(ctx)
		cancel()
		stop()
		select {
		case <-finished:
		default:
			t.Fatal("shutdown returned while the scaler was still running")
		}
	})
}
