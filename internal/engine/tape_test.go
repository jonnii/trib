package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestATapeHasTheEnd(t *testing.T) {
	var tape Tape
	tape.begin()
	tape.Write([]byte("one\nna\xc3"))
	text, from, at, more := tape.Since(0)
	if text != "one\nna" || from != 0 || at != 6 {
		t.Errorf("got %q from %d to %d", text, from, at)
	}
	tape.Write([]byte("\xafve \xff\n"))
	select {
	case <-more:
	default:
		t.Error("doesn't say that there is more")
	}
	if text, from, at, _ = tape.Since(at); text != "ïve ?\n" || from != 6 || at != 13 {
		t.Errorf("got %q from %d to %d", text, from, at)
	}
	tape.begin()
	if text, _, at, _ = tape.Since(at); text != "--- starts again ---\n" {
		t.Errorf("got %q", text)
	}
	line := strings.Repeat("x", 99) + "\n"
	for range 1000 {
		tape.Write([]byte(line))
	}
	text, from, to, _ := tape.Since(at)
	if from <= at || to != at+100_000 || len(text) > mostTape || len(text) < mostTape-200 || !strings.HasPrefix(text, line) {
		t.Errorf("got %d bytes from %d to %d", len(text), from, to)
	}

	var copied Tape
	copied.Put(from, text)
	copied.Put(to, "more")
	if got, start, end, _ := copied.Since(to); got != "more" || start != to || end != to+4 {
		t.Errorf("got %q from %d to %d", got, start, end)
	}
	copied.Put(0, "another")
	if got, start, _, _ := copied.Since(end64); got != "another" || start != 0 {
		t.Errorf("got %q from %d", got, start)
	}
}

const end64 = 1 << 40

func TestTapesKeepTheLastOnes(t *testing.T) {
	var ts tapes
	first := ts.open(Job{Check: "a", Commit: "1"})
	if ts.open(Job{Check: "a", Commit: "1", Turn: func(bool) {}}) != first {
		t.Error("the same job has another tape")
	}
	for i := range mostTapes {
		ts.open(Job{Check: "b", Commit: strings.Repeat("x", i)})
	}
	if ts.find(first.id) != nil || len(ts.last) != mostTapes {
		t.Errorf("kept %d", len(ts.last))
	}
}

// A check that a worker lost goes on with the same tape on the next one.
func TestAWorkerPassesOnWhatAJobPrints(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	stop := worker(t, a, address, "fast=1", 1)
	dir := t.TempDir()
	job := b.unpushed("echo hello; while ! test -e "+dir+"/go; do sleep 0.05; done; echo bye", "fast")
	job.Tape = &Tape{id: "tape"}
	ended := make(chan outcome, 1)
	var out bytes.Buffer
	go func() {
		res, err := p.Run(context.Background(), job, &out)
		ended <- outcome{res: res, err: err}
	}()
	printed := func(want string) func() bool {
		return func() bool { text, _, _, _ := job.Tape.Since(0); return text == want }
	}
	eventually(t, "it printed something", printed("hello\n"))
	if s := p.status(); len(s.Workers) != 1 || len(s.Workers[0].Jobs) != 1 || s.Workers[0].Jobs[0].Tape != "tape" {
		t.Errorf("the status is %+v", s)
	}
	stop()
	worker(t, a, address, "fast=1", 1)
	eventually(t, "it printed that again", printed("hello\n--- starts again ---\nhello\n"))
	os.WriteFile(dir+"/go", nil, 0o644)
	if o := <-ended; o.err != nil || !o.res.Passed || out.String() != "hello\nbye\n" {
		t.Errorf("%+v, %v:\n%s", o.res, o.err, &out)
	}
	if !printed("hello\n--- starts again ---\nhello\nbye\n")() {
		text, _, _, _ := job.Tape.Since(0)
		t.Errorf("the tape has %q", text)
	}
}

// CheckOutputOnThePage makes sure that people see what a check prints before it ends.
func CheckOutputOnThePage(t *testing.T, handler func(context.Context, *Trib, string, string) http.Handler) {
	a, b := twoMachines(t)
	dir := t.TempDir()
	a.checking("echo hello; while ! test -e " + dir + "/go; do sleep 0.05; done; echo bye")
	a.git("commit", "-q", "-m", "a slow check")
	a.git("push", "-q", "origin", "main")
	_, address := pooled(t, b)
	worker(t, a, address, "fast=1", 1)
	const password = "a long enough password"
	page := httptest.NewServer(handler(context.Background(), a.Trib, "main", password))
	t.Cleanup(page.Close)
	if err := b.WatchPage(page.URL, password); err != nil {
		t.Fatal(err)
	}
	b.watch()
	tape := ""
	eventually(t, "the check runs", func() bool {
		s, err := a.Snapshot(context.Background(), "main")
		if err == nil && len(s.Stages[0].Checks) == 1 && s.Stages[0].Checks[0].State == CheckStateRunning {
			tape = s.Stages[0].Checks[0].Tape
		}
		return tape != ""
	})
	look := func(tape string) (next func() (text, state string)) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		t.Cleanup(cancel)
		req, _ := http.NewRequestWithContext(ctx, "GET", page.URL+OutputPath+"?tape="+tape, nil)
		req.SetBasicAuth("ann", password)
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("%v, %v", res, err)
		}
		t.Cleanup(func() { res.Body.Close() })
		lines := bufio.NewScanner(res.Body)
		return func() (string, string) {
			t.Helper()
			for lines.Scan() {
				if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
					var got struct{ Text, State string }
					if err := json.Unmarshal([]byte(data), &got); err != nil {
						t.Fatal(err)
					}
					return got.Text, got.State
				}
			}
			t.Fatal("it ended")
			return "", ""
		}
	}
	// It may take a moment until trib watch listens to the page.
	is := func(next func() (string, string), want, state string) {
		t.Helper()
		for {
			if text, now := next(); text == want && now == state {
				return
			} else if text != "" || now != "away" {
				t.Fatalf("got %q, %q", text, now)
			}
		}
	}
	first := look(tape)
	is(first, "hello\n", "")
	is(look(tape), "hello\n", "")
	is(look("unknown"), "", "gone")
	os.WriteFile(dir+"/go", nil, 0o644)
	is(first, "bye\n", "")

	// The page may only take that from trib watch.
	res, err := http.Post(page.URL+OutputPath, "application/json", strings.NewReader("{}"))
	if err != nil || res.StatusCode != http.StatusUnauthorized {
		t.Errorf("%v, %v", res, err)
	}
}
