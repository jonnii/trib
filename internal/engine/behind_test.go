package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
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
	run := func(b Backend, job Job) (string, chan Result) {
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
		return "", done
	}

	_, slowDone := run(later, slow)
	eventually(t, "it runs while there is nothing else", func() bool { return starts() == 1 })
	_, urgentDone := run(first, urgent)
	eventually(t, "work to land runs", func() bool { return is("urgent") })
	time.Sleep(200 * time.Millisecond)
	if starts() != 1 {
		t.Error("it ran next to work to land")
	}
	os.WriteFile(at("landed"), nil, 0o644)
	<-urgentDone
	eventually(t, "it starts over after that", func() bool { return starts() == 2 })
	os.WriteFile(at("go"), nil, 0o644)
	<-slowDone

	// It doesn't give way forever.
	os.Remove(at("landed"))
	os.Remove(at("urgent"))
	later.limit = 100 * time.Millisecond
	_, urgentDone = run(first, urgent)
	eventually(t, "work to land runs", func() bool { return is("urgent") })
	_, slowDone = run(later, slow)
	select {
	case <-slowDone:
	case <-time.After(10 * time.Second):
		t.Error("it never got its turn")
	}
	os.WriteFile(at("landed"), nil, 0o644)
	<-urgentDone
}
