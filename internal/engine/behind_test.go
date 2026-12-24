package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
			res, err := b.Run(context.Background(), job, &out)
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
	time.Sleep(200 * time.Millisecond)
	if starts() != 1 {
		t.Error("it ran next to work to land")
	}
	if got := said(); got != "[true false]" {
		t.Errorf("want it to say that it runs and then that it waits, got %s", got)
	}
	os.WriteFile(at("landed"), nil, 0o644)
	<-urgentDone
	eventually(t, "it starts over after that", func() bool { return starts() == 2 })
	if got := said(); got != "[true false true]" {
		t.Errorf("want it to say that it runs again, got %s", got)
	}

	// Another one, of any later stage or a search for what broke one, waits for its turn.
	next := run(behindOf(first), Job{Check: "next", Commit: head, Command: "touch " + at("next")})
	time.Sleep(200 * time.Millisecond)
	if is("next") {
		t.Error("two ran at once")
	}
	os.WriteFile(at("go"), nil, 0o644)
	<-slowDone
	<-next

	// It doesn't give way forever.
	os.Remove(at("landed"))
	os.Remove(at("urgent"))
	later.limit = 100 * time.Millisecond
	urgentDone = run(first, urgent)
	eventually(t, "work to land runs", func() bool { return is("urgent") })
	slowDone = run(later, slow)
	select {
	case <-slowDone:
	case <-time.After(10 * time.Second):
		t.Error("it never got its turn")
	}
	os.WriteFile(at("landed"), nil, 0o644)
	<-urgentDone
}
