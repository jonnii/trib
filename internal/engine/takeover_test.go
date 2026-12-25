package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// asWatch makes a recorder for a trib watch that began some time ago.
func asWatch(f *fixture, ago time.Duration) *recorder {
	r := newRecorder(f.repo, "main")
	r.log.writer = newWriter()
	r.log.writer.Began = time.Now().Add(-ago)
	return r
}

// again makes another clone like this one.
func (f *fixture) again() *fixture {
	f.t.Helper()
	repo, out := Repo{Dir: f.t.TempDir()}, &bytes.Buffer{}
	f.copy(f.repo.Dir, repo.Dir)
	return &fixture{newTrib(repo, newLocal(repo, 2), out), f.t, out, f.log}
}

// endlessBackend has checks that run until they are stopped.
type endlessBackend struct{}

func (endlessBackend) Run(ctx context.Context, _ Job, _ io.Writer) (Result, error) {
	<-ctx.Done()
	return Result{}, ctx.Err()
}

func (f *fixture) wantReport(ref, want string) {
	f.t.Helper()
	if err := f.repo.fetch(context.Background(), "main"); err != nil {
		f.t.Fatal(err)
	}
	var got any
	if err := f.repo.readReport(ref, &got); err != nil {
		f.t.Fatal(err)
	}
	if data, _ := json.Marshal(got); string(data) != want {
		f.t.Fatalf("%s says %s, want %s", ref, data, want)
	}
}

func TestOlderWatchDoesNotReplaceReports(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	older, newer := asWatch(a, time.Hour), asWatch(b, 0)
	say := func(r *recorder, name, report string, kind EventKind) {
		t.Helper()
		if err := r.flush(ctx, nil, changing([]Event{{Kind: kind}}, name, []byte(report))...); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"queue/main", "live/fast", "hotfixes/production", "promote/done/production"} {
		say(older, name, `{"by":"older"}`, "one")
		say(newer, name, `{"by":"newer"}`, "two")
		say(older, name, `{"by":"older, at its end"}`, "three")
		a.wantReport(protocol.Root+name, `{"by":"newer"}`)
	}
	// What isn't about a report happened all the same.
	if err := older.flush(ctx, nil, Event{Kind: RunEnded}); err != nil {
		t.Fatal(err)
	}
	want := []string{"one", "two", "one", "two", "one", "two", "one", "two", RunEnded}
	if got := b.happened(); !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	// Cutting the log short keeps who speaks for what.
	if err := newer.log.add(ctx, make([]Event, 2*keepEvents), nil); err != nil {
		t.Fatal(err)
	}
	fresh := asWatch(a, time.Hour)
	say(fresh, "queue/main", `{"by":"older"}`, "four")
	b.wantReport(protocol.Queue+"main", `{"by":"newer"}`)
}

// The newer one may be gone, for example if somebody only tried something.
func TestOlderWatchGoesOnAfterSilence(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	older, newer := asWatch(a, time.Hour), asWatch(b, 0)
	long := Event{Kind: "tried", Time: time.Now().Add(-2 * quietAfter)}
	if err := newer.flush(ctx, nil, changing([]Event{long}, "queue/main", []byte(`{"n":1}`))...); err != nil {
		t.Fatal(err)
	}
	if err := older.flush(ctx, nil, changing(nil, "queue/main", []byte(`{"n":2}`))...); err != nil {
		t.Fatal(err)
	}
	b.wantReport(protocol.Queue+"main", `{"n":2}`)
}

// A trib from before this says nothing about who it is, and writes over everything.
func TestWatchPutsItsReportBack(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	newer, unknown := asWatch(b, 0), newRecorder(a.repo, "main")
	for i, r := range []*recorder{newer, unknown} {
		for _, name := range []string{"queue/main", "live/fast"} {
			if err := r.flush(ctx, nil, changing(nil, name, fmt.Appendf(nil, `{"n":%d}`, i+1))...); err != nil {
				t.Fatal(err)
			}
		}
	}
	if newer.disturbed() {
		t.Fatal("it can't know that before it fetches")
	}
	b.wantReport(protocol.Queue+"main", `{"n":2}`)
	if !newer.disturbed() {
		t.Fatal("it didn't notice")
	}
	if err := newer.flush(ctx, nil); err != nil {
		t.Fatal(err)
	}
	a.wantReport(protocol.Queue+"main", `{"n":1}`)
	a.wantReport(protocol.Live+"fast", `{"n":2}`) // that is how trib run looks too
	if newer.disturbed() {
		t.Fatal("it goes on about it")
	}
}

func TestOlderWatchOnlyLands(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	older, newer := asWatch(a, time.Hour), asWatch(b, 0)
	if err := newer.claim(ctx, "queue/main"); err != nil {
		t.Fatal(err)
	}
	a.push("x")
	head := a.git("rev-parse", "HEAD")
	report := changing(nil, "queue/main", []byte(`{"n":1}`))
	with := func(name string) git.Transaction { return git.Transaction{{Ref: git.Branch(name), New: head}} }
	if err := older.flush(ctx, with("landed"), report...); err != nil {
		t.Fatal(err)
	}
	report[0].must = true
	if err := older.flush(ctx, with("quarantined"), report...); !errors.Is(err, errTakenOver) {
		t.Fatalf("got %v", err)
	}
	if got := a.git("ls-remote", "--heads", "origin", "landed", "quarantined"); got != head+"\trefs/heads/landed" {
		t.Errorf("the remote has %q", got)
	}
}

// As on 2026-12-25: while one trib watch ends, the next one already checks something.
func TestTakingOverWhileChecksRun(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		c := b.again()
		a.work("one", "one", "ok")
		a.handOver()
		start := func(f *fixture) (stop func()) {
			ctx, cancel := context.WithCancel(context.Background())
			tr := newTrib(f.repo, endlessBackend{}, f.out)
			tr.drain = time.Millisecond
			done := make(chan struct{})
			go func() {
				defer close(done)
				tr.Watch(ctx, "main", "", 20*time.Millisecond, true)
			}()
			return func() { cancel(); <-done }
		}
		checking := func(run string) (now string) {
			eventually(t, "checking", func() bool {
				if a.repo.fetch(context.Background(), "main") != nil {
					return false
				}
				var rep QueueReport
				if a.repo.readReport(protocol.Queue+"main", &rep) != nil || rep.Run == nil {
					return false
				}
				now = rep.Run.ID
				return now != run
			})
			return now
		}
		stopOlder := start(b)
		first := checking("")
		stopNewer := start(c)
		defer stopNewer()
		second := checking(first)
		stopOlder()
		if err := a.repo.fetch(context.Background(), "main"); err != nil {
			t.Fatal(err)
		}
		var rep QueueReport
		if err := a.repo.readReport(protocol.Queue+"main", &rep); err != nil || rep.Run == nil || rep.Run.ID != second || rep.Checking == nil {
			t.Fatalf("after the older one ended, the report has run %+v, checking %+v: %v", rep.Run, rep.Checking, err)
		}
		if w := a.queued().Requests; len(w) != 1 || w[0].State != QueueStateChecking {
			t.Errorf("the queue is %+v", w)
		}
	}, a, b)
}
