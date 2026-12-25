package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// happened lists the events that everybody can see, in short.
func (f *fixture) happened() (kinds []string) {
	f.t.Helper()
	if _, _, err := f.sync(context.Background(), "main"); err != nil {
		f.t.Fatal(err)
	}
	events, err := f.Events("main")
	if err != nil {
		f.t.Fatal(err)
	}
	last := int64(0)
	for _, e := range events {
		if e.N <= last {
			f.t.Fatalf("event %d comes after %d", e.N, last)
		}
		last = e.N
		kinds = append(kinds, strings.TrimSpace(string(e.Kind)+" "+e.Branch))
	}
	return kinds
}

// inOrder says whether all of these happened, one after the other.
func inOrder(happened []string, want ...string) bool {
	for _, kind := range happened {
		if len(want) > 0 && kind == want[0] {
			want = want[1:]
		}
	}
	return len(want) == 0
}

func TestEventsOfALanding(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.git("switch", "-q", "-c", "work")
		if err := a.Start(context.Background(), "main", "Add x"); err != nil {
			t.Fatal(err)
		}
		stop := b.watch()
		eventually(t, "the announcement is written down", func() bool { return inOrder(a.happened(), "work-started work") })
		a.write("x", "")
		a.git("commit", "-q", "-m", "add x")
		if err := a.land(); err != nil {
			t.Fatalf("%v\n%s", err, b.out)
		}
		want := []string{"work-started work", "work-handed-over work", "work-checking work", "check-started work", "check-passed work", "work-landed work", "stage-passed"}
		eventually(t, "all of it is written down", func() bool { return inOrder(a.happened(), want...) })

		a.git("switch", "-q", "-c", "bad", "origin/main")
		a.write("broken", "")
		a.git("commit", "-q", "-m", "break it")
		if err := a.land(); err == nil {
			t.Fatal("it landed")
		}
		want = append(want, "work-handed-over bad", "check-failed bad", "work-returned bad")
		eventually(t, "the failure is written down", func() bool { return inOrder(a.happened(), want...) })
		stop()

		// Another watcher goes on from there, and finds what it missed.
		before := len(a.happened())
		a.git("push", "-q", "origin", "--delete", "bad")
		stop = b.watch()
		eventually(t, "the deletion is written down", func() bool { return inOrder(a.happened(), append(want, "work-gone bad")...) })
		stop()
		for _, kind := range a.happened()[before:] {
			if strings.HasPrefix(kind, "work-") && kind != "work-gone bad" {
				t.Errorf("%s was written down again", kind)
			}
		}
		var history strings.Builder
		err := a.StreamEvents(t.Context(), "main", 0, func(events []Event) error {
			for _, e := range events {
				fmt.Fprintln(&history, e)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{"started: Add x (work)\n", "landed: Add x (work) as ", "handed back: break it (bad): good failed"} {
			if !strings.Contains(history.String(), line) {
				t.Errorf("%q isn't in:\n%s", line, history.String())
			}
		}
	}, a, b)
}

func TestStreamEventsFollowsOnlyNewEvents(t *testing.T) {
	a, b := twoMachines(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	writer := newEventLog(b.repo, "main")
	if err := writer.add(ctx, []Event{{Kind: "first"}}, nil); err != nil {
		t.Fatal(err)
	}
	var got []EventKind
	err := a.StreamEvents(ctx, "main", time.Millisecond, func(events []Event) error {
		for _, e := range events {
			got = append(got, e.Kind)
		}
		if len(got) == 1 {
			return writer.add(ctx, []Event{{Kind: "next"}}, nil)
		}
		cancel()
		return nil
	})
	if err != nil || !slices.Equal(got, []EventKind{"first", "next"}) {
		t.Fatalf("got %v, err %v", got, err)
	}
}

func TestEventsFromTwoWriters(t *testing.T) {
	t.Parallel()
	t.Run("local", func(t *testing.T) { testEventsFromTwoWriters(t, twoMachines) })
	t.Run("git", func(t *testing.T) { testEventsFromTwoWriters(t, gitTransferMachines) })
}

func testEventsFromTwoWriters(t *testing.T, machines func(*testing.T) (*fixture, *fixture)) {
	a, b := machines(t)
	ctx := context.Background()
	logs := []*eventLog{newEventLog(a.repo, "main"), newEventLog(b.repo, "main")}
	for i := range 10 {
		if err := logs[i%2].add(ctx, []Event{{Kind: EventKind(fmt.Sprint(i))}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	if got := a.happened(); !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

// Many are read with git, and then the log is cut short under someone who read it before.
// If a push gets there but its reply doesn't, and then nothing gets through for a while, what it
// brought isn't written down again along with what happened since.
func TestEventsOnceIfTheReplyIsLost(t *testing.T) {
	for _, others := range []bool{false, true} {
		t.Run(fmt.Sprintf("others=%t", others), func(t *testing.T) {
			a, b := twoMachines(t)
			ctx := t.Context()
			r := newRecorder(a.repo, "main")
			remote := a.git("remote", "get-url", "origin")
			hook := filepath.Join(remote, "hooks", "post-receive") // it runs once the refs have moved
			if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hook, []byte("#!/bin/sh\nmv '"+remote+"' '"+remote+".gone'\nkill -9 $PPID\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			r.record(Event{Kind: "one"}, Event{Kind: "two"})
			if err := r.flush(ctx, nil); err == nil {
				t.Fatal("it knows that they got there")
			}
			if err := os.Rename(remote+".gone", remote); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(hook); err != nil {
				t.Fatal(err)
			}
			want := []string{"one", "two", "three"}
			if others {
				b.happened()
				if err := newEventLog(b.repo, "main").add(ctx, []Event{{Kind: "other"}}, nil); err != nil {
					t.Fatal(err)
				}
				want = []string{"one", "two", "other", "three"}
			}
			r.record(Event{Kind: "three"})
			if err := r.flush(ctx, nil); err != nil {
				t.Fatal(err)
			}
			if got := b.happened(); !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

// A trib watch that takes over can hear of commits that landed after its own look at the
// branch. It doesn't take that for a step back.
func TestTakingOverFromOneThatKnowsMore(t *testing.T) {
	a, b := twoMachines(t)
	ctx := t.Context()
	watch := func(f *fixture, ago time.Duration) *observer {
		f.events = asWatch(f, ago)
		return &observer{Trib: f.watchTask(f.backend), branch: "main"}
	}
	look := func(o *observer) {
		t.Helper()
		if err := o.look(ctx, time.Nanosecond); err != nil {
			t.Fatal(err)
		}
		if err := o.events.flush(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	older, newer := watch(a, time.Hour), watch(b, 0)
	look(older)
	if err := b.repo.fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	a.pushAll("x", "y")
	look(older)
	fetched.Store(b.repo.Dir, completedFetch{"main", time.Now(), time.Now()}) // just before that
	newer.look(ctx, time.Hour)
	newer.events.flush(ctx, nil)
	look(newer)
	want := []string{"commit-pushed", "commit-pushed", "commit-pushed"}
	got := slices.DeleteFunc(a.happened(), func(kind string) bool { return kind != "commit-pushed" })
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestEventsAreCutShort(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	writer, reader := newEventLog(a.repo, "main"), newEventLog(b.repo, "main")
	for range 25 {
		if err := writer.add(ctx, []Event{{Kind: "small"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []Event {
		t.Helper()
		if err := b.repo.fetchEvents(ctx, protocol.Events+"main"); err != nil {
			t.Fatal(err)
		}
		events, err := reader.read()
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	if n := len(read()); n != 25 {
		t.Fatalf("read %d events, want 25", n)
	}
	if err := writer.add(ctx, make([]Event, 2*keepEvents), nil); err != nil {
		t.Fatal(err)
	}
	last := int64(25 + 2*keepEvents) // what comes after that isn't shown
	events := read()
	if events[len(events)-1].N != last {
		t.Errorf("the last one has number %d, want %d", events[len(events)-1].N, last)
	}
	fresh, err := newEventLog(b.repo, "main").read()
	if err != nil || len(fresh) != keepEvents || fresh[len(fresh)-1].N != last {
		t.Errorf("someone new reads %d events: %v", len(fresh), err)
	}
}

// Whatever a report changes to, the edits get there, also after they were written down.
func TestEditsAddUp(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	var anything func(depth int) any
	anything = func(depth int) any {
		switch n := random.IntN(7); {
		case n < 2 && depth > 0:
			list := []any{}
			for range random.IntN(5) {
				list = append(list, anything(depth-1))
			}
			return list
		case n < 4 && depth > 0:
			fields := map[string]any{}
			for _, name := range []string{"a", "b", "c"} {
				if random.IntN(2) == 0 {
					fields[name] = anything(depth - 1)
				}
			}
			return fields
		case n == 4:
			return nil
		case n == 5:
			return float64(random.IntN(3))
		}
		return []any{"x", "", false, 0.5}[random.IntN(4)]
	}
	added := state{}
	var now any
	for i := range 5000 {
		if list, ok := now.([]any); ok && random.IntN(2) == 0 && len(list) > 0 {
			// Mostly something is added to a list, or taken from it.
			at := random.IntN(len(list))
			now = slices.Concat(list[:at], []any{anything(2)}, list[at+random.IntN(2):])
		} else {
			now = anything(3)
		}
		data, err := json.Marshal(Event{Changes: map[string][]edit{"x": edits(added["x"], now)}})
		if err != nil {
			t.Fatal(err)
		}
		var e Event
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		if err := added.take(e); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if !reflect.DeepEqual(added["x"], now) {
			t.Fatalf("%d: got %v, want %v, from %s", i, added["x"], now, data)
		}
	}
}

// A push that brings a report brings what changed it too, and an older one never comes after
// a newer one.
func TestReportsFollowFromEvents(t *testing.T) {
	t.Parallel()
	t.Run("local", func(t *testing.T) { testReportsFollowFromEvents(t, twoMachines) })
	t.Run("git", func(t *testing.T) { testReportsFollowFromEvents(t, gitTransferMachines) })
}

func testReportsFollowFromEvents(t *testing.T, machines func(*testing.T) (*fixture, *fixture)) {
	a, b := machines(t)
	ctx := context.Background()
	r := newRecorder(a.repo, "main")
	r.record(changing(nil, "queue/main", []byte(`{"n":1}`))...)
	r.record(changing([]Event{{Kind: "second"}}, "queue/main", []byte(`{"n":2,"list":["x"]}`))...)
	if err := r.flush(ctx, nil, changing(nil, "live/fast", []byte(`{"n":3}`))...); err != nil {
		t.Fatal(err)
	}
	r.record(changing([]Event{{Kind: "third"}}, "queue/main", []byte(`{"n":2,"list":["x","y"]}`))...)
	// What can't get there takes the events that depend on it along, but not the others.
	never := git.Transaction{{Mode: git.FastForward, Ref: "refs/heads/main", New: "HEAD~99"}}
	if err := r.flush(ctx, never, Event{Kind: "never"}); err == nil {
		t.Fatal("it got there")
	}
	if err := r.flush(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := b.happened(); !slices.Equal(got, []string{"second", "third"}) {
		t.Errorf("got %v", got)
	}
	log := newEventLog(b.repo, "main")
	check := func() {
		t.Helper()
		if _, err := log.read(); err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(log.state); got != "map[live/fast:map[n:3] queue/main:map[list:[x y] n:2]]" {
			t.Errorf("the events add up to %s", got)
		}
	}
	check()
	var queue any
	if err := b.repo.readReport(protocol.Queue+"main", &queue); err != nil || !reflect.DeepEqual(queue, log.state["queue/main"]) {
		t.Errorf("the report says %v: %v", queue, err)
	}
	// They still do once the older ones are gone, to those who read them before and to others.
	if err := r.log.add(ctx, make([]Event, 2*keepEvents), nil); err != nil {
		t.Fatal(err)
	}
	b.happened()
	check()
	log = newEventLog(b.repo, "main")
	check()
}

// One reader stays offline through two cuts. Another follows every push.
// Compare both with a fresh reader and the values supplied by the writer.
func TestReadersAcrossCompactions(t *testing.T) {
	a, b := twoMachines(t)
	ctx := t.Context()
	writer := newEventLog(a.repo, "main")
	live, offline := newEventLog(b.repo, "main"), newEventLog(b.repo, "main")
	for i := range 7 {
		if i == 2 || i == 4 {
			// Reach the production threshold without writing thousands of filler events.
			writer.since = 2 * keepEvents
		}
		events := changing([]Event{{Kind: WorkLanded, Commit: fmt.Sprint(i)}}, "queue/main", fmt.Appendf(nil, `{"n":%d}`, i))
		if err := writer.add(ctx, events, nil); err != nil {
			t.Fatal(err)
		}
		if err := b.repo.fetchEvents(ctx, protocol.Events+"main"); err != nil {
			t.Fatal(err)
		}
		readers := []*eventLog{live, newEventLog(b.repo, "main")}
		if i == 0 || i >= 5 {
			readers = append(readers, offline)
		}
		for _, reader := range readers {
			got, err := reader.read()
			if err != nil {
				t.Fatal(err)
			}
			want := state{"queue/main": map[string]any{"n": float64(i)}}
			if !reflect.DeepEqual(reader.state, want) || reader.last != writer.last || !reflect.DeepEqual(got, writer.events) {
				t.Fatalf("push %d: reader at %d has %v and %d events, want %d, %v and %d events", i, reader.last, reader.state, len(got), writer.last, want, len(writer.events))
			}
		}
	}
	if writer.last != 9 {
		t.Fatalf("want seven updates and two snapshots, got %d", writer.last)
	}
}

// What only the older events said must not look new to the next trib watch.
func TestNothingIsNewsAgainAfterTheEventsAreCutShort(t *testing.T) {
	a, _ := twoMachines(t)
	ctx := t.Context()
	a.git("switch", "-q", "-c", "idle")
	a.write("x", "")
	a.git("commit", "-q", "-m", "idle work")
	a.git("push", "-q", "origin", "idle")
	restart := func() (*recorder, []string) {
		t.Helper()
		a.events = newRecorder(a.repo, "main")
		o := &observer{Trib: a.watchTask(a.backend), branch: "main"}
		if err := o.look(ctx, time.Nanosecond); err != nil {
			t.Fatal(err)
		}
		if err := o.events.flush(ctx, nil); err != nil {
			t.Fatal(err)
		}
		// Somebody who read the older events still has them, so this has to be someone new.
		events, err := newEventLog(a.repo, "main").read()
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, e := range events {
			if e.Kind != "" {
				kinds = append(kinds, string(e.Kind)+" "+e.Branch)
			}
		}
		return o.events, kinds
	}
	r, got := restart()
	if !slices.Contains(got, "work-pushed idle") {
		t.Fatalf("the push isn't there: %v", got)
	}
	// It has to outlast more than one cut, by one that wrote the events or read them.
	for range 2 {
		if err := r.log.add(ctx, make([]Event, 2*keepEvents), nil); err != nil {
			t.Fatal(err)
		}
		if r, got = restart(); len(got) > 0 {
			t.Errorf("written down again: %v", got)
		}
	}
}

// It has to wait as soon as it is handed over, before the queue gets to it.
func TestHeldWorkIsNamedWhileOtherWorkIsChecked(t *testing.T) {
	a, b := stackedOn(t, "test")
	// Only checks that say which files they need let other work go ahead.
	a.write("trib.yaml", "checks:\n  good:\n    run: until test -e "+a.log+".go; do sleep 0.05; done\n    files: [one]\nstages:\n  - {name: fast, checks: [good]}\nadapters:\n  stacks: test\n")
	b.says(`{"branches": []}`)
	a.git("commit", "-q", "-am", "wait")
	a.git("push", "-q", "origin", "main")
	a.work("first", "one", "")
	a.handOver()
	b.overtakeEvery = 100 * time.Millisecond
	stop := b.watch()
	defer stop()
	eventually(t, "it is being checked", func() bool { return a.request("first").State == "checking" })
	b.says(`{"branches": [{"name": "top", "on": "bottom"}, {"name": "bottom", "on": "main"}]}`)
	a.onTop("bottom", "origin/main", "two")
	a.onTop("top", "origin/main", "three") // as if bottom was changed after that
	a.handOver()
	eventually(t, "it is held", func() bool {
		return slices.ContainsFunc(a.happened(), func(kind string) bool { return strings.HasPrefix(kind, WorkHeld) })
	})
	events, err := a.Events("main")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == WorkHeld && (e.Branch != "top" || e.Commit == "" || e.Title != "add three" || e.By == "") {
			t.Errorf("doesn't say what is held: %+v", e)
		}
	}
	if err := os.WriteFile(a.log+".go", nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestShortenKeepsNewestVisibleEvents(t *testing.T) {
	log := newEventLog(Repo{}, "main")
	log.events = []Event{{N: 1, Kind: WorkLanded}}
	batch := make([]Event, keepEvents+1)
	for i := range batch {
		batch[i] = Event{N: int64(i + 2), Kind: WorkLanded}
	}
	batch[1].Kind = Noted
	batch[len(batch)-1].Kind = Noted
	got := log.shorten(batch, state{})
	if len(got) != keepEvents+1 || got[0].N != 1 || got[1].N != 2 || got[2].N != 4 || got[keepEvents-1].N != keepEvents+1 || got[keepEvents].Kind != Noted || got[keepEvents].N != keepEvents+3 {
		t.Fatal("lost or reordered events at the batch boundary")
	}
}

func TestLocalMirrors(t *testing.T) {
	tx := git.Transaction{
		{Mode: git.FastForward, Ref: "refs/heads/main", New: "merge"},
		{Ref: protocol.Requests + "main/topic", Old: "marker"},
		{Ref: "refs/heads/" + protocol.RequestBranches + "main/other", Old: "marker"},
		{Ref: git.Branch(hotfixBranch("prod")), Old: "tip"},
		{Ref: protocol.Events + "main", Old: "last", New: "next"},
	}
	want := "update refs/trib/branches/main merge\nupdate refs/remotes/origin/main merge\ndelete refs/trib/branches/trib/hotfix/prod\nupdate refs/trib/events/main next\n"
	if got := localMirrors(tx).UpdateRefInput(); got != want {
		t.Errorf("local mirrors = %q", got)
	}
}
