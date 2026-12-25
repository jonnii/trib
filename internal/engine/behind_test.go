package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestLaterStagesGiveWay(t *testing.T) {
	f := newFixture(t)
	head := f.git("rev-parse", "main")
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	is := func(name string) bool { _, err := os.Stat(at(name)); return err == nil }
	first := newLocal(f.repo, 2)
	later := behindOf(first).(*behind)

	// It leaves a mark each time it starts, and ends once it is let go.
	slow := Job{Check: "slow", Commit: head, Command: "echo started; echo x >> " + at("slow") + "; until test -e " + at("go") + "; do sleep 0.02; done"}
	urgent := Job{Check: "urgent", Commit: head, Command: "touch " + at("urgent") + "; until test -e " + at("landed") + "; do sleep 0.02; done"}
	starts := func() int { data, _ := os.ReadFile(at("slow")); return bytes.Count(data, []byte("x")) }
	run := func(b Backend, job Job) chan Result {
		var out bytes.Buffer
		done := make(chan Result, 1)
		go func() {
			res, err := b.Run(t.Context(), job, &out)
			if err != nil || !res.Passed {
				t.Errorf("%s: %+v, %v", job.Check, res, err)
			}
			if job.Check == "slow" && strings.Count(out.String(), "started") != 1 {
				t.Errorf("want the output of one run, got %q", out.String())
			}
			done <- res
		}()
		return done
	}

	var mu sync.Mutex
	var turns []bool
	slow.Turn = func(running bool) { mu.Lock(); defer mu.Unlock(); turns = append(turns, running) }
	said := func() string { mu.Lock(); defer mu.Unlock(); return fmt.Sprint(turns) }

	slowDone := run(later, slow)
	eventually(t, "it runs while there is nothing else", func() bool { return starts() == 1 })
	urgentDone := run(first, urgent)
	eventually(t, "work to land runs", func() bool { return is("urgent") })
	eventually(t, "the slow check yields", func() bool { return said() == "[true false]" })
	if starts() != 1 {
		t.Error("it ran next to work to land")
	}
	if got := said(); got != "[true false]" {
		t.Errorf("want it to say that it runs and then that it waits, got %s", got)
	}
	if err := os.WriteFile(at("landed"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	<-urgentDone
	eventually(t, "it starts over after that", func() bool { return starts() == 2 })
	if got := said(); got != "[true false true]" {
		t.Errorf("want it to say that it runs again, got %s", got)
	}

	if err := os.WriteFile(at("go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	<-slowDone
}

// gatedChecks lets the test observe exactly when the scheduler starts a job.
type gatedChecks chan struct{}

func (g gatedChecks) Run(ctx context.Context, _ Job, _ io.Writer) (Result, error) {
	select {
	case g <- struct{}{}:
		return Result{Passed: true}, nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func TestLaterStagesShareOneSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := newDemand()
		run := func(name CheckName) gatedChecks {
			started := make(gatedChecks)
			b := &behind{Backend: started, first: first, limit: time.Minute}
			go func() {
				if _, err := b.Run(t.Context(), Job{Check: name}, io.Discard); err != nil {
					t.Error(err)
				}
			}()
			synctest.Wait()
			return started
		}
		slow := run("slow")
		next := run("next")
		// The slow check is blocked inside Run. The next must not have entered it.
		select {
		case <-next:
			t.Error("two later checks ran at once")
			<-slow
			return
		default:
		}
		<-slow
		<-next
	})
}

func TestLaterStagesEventuallyRunDespiteDemand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := newDemand()
		defer first.add()()
		started := make(gatedChecks)
		b := &behind{Backend: started, first: first, limit: time.Minute}
		start := time.Now()
		go func() {
			if _, err := b.Run(t.Context(), Job{Check: "slow"}, io.Discard); err != nil {
				t.Error(err)
			}
		}()
		<-started
		if elapsed := time.Since(start); elapsed != b.limit {
			t.Fatalf("waited %s, want %s", elapsed, b.limit)
		}
	})
}
