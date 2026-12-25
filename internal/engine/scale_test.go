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
		{time.Minute, load{workers: 1, each: 2, running: 2}, 1},
		{time.Minute, load{workers: 1, each: 2, running: 2, waiting: 3}, 3},
		{time.Minute, load{workers: 1, each: 2, running: 2, waiting: 5}, 3}, // the others are still starting
		{time.Minute, load{workers: 3, each: 2, running: 6, waiting: 9}, 4},
		{time.Minute, load{workers: 4, each: 2, running: 1}, 4}, // which one would go?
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
