package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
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
	for i, e := range events {
		if e.N != int64(i+1) {
			f.t.Fatalf("event %d has number %d", i+1, e.N)
		}
		kinds = append(kinds, strings.TrimSpace(e.Kind+" "+e.Branch))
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
	a.out.Reset()
	if err := a.SayEvents(context.Background(), "main", 500, false, false, time.Second); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"  started: Add x (work)\n", "  landed: Add x (work) as ", "  handed back: break it (bad): good failed"} {
		if !strings.Contains(a.out.String(), line) {
			t.Errorf("%q isn't in:\n%s", line, a.out)
		}
	}
}

func TestEventsFromTwoWriters(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	logs := []*eventLog{newEventLog(a.repo, "main"), newEventLog(b.repo, "main")}
	for i := range 10 {
		if err := logs[i%2].add(ctx, []Event{{Kind: fmt.Sprint(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	if got := a.happened(); !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

// Many are read with git, and then the log is cut short under someone who read it before.
func TestEventsAreCutShort(t *testing.T) {
	a, b := twoMachines(t)
	ctx := context.Background()
	writer, reader := newEventLog(a.repo, "main"), newEventLog(b.repo, "main")
	for range 25 {
		if err := writer.add(ctx, []Event{{Kind: "small"}}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []Event {
		t.Helper()
		if err := b.repo.fetchEvents(ctx, eventRefs+"main"); err != nil {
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
	if err := writer.add(ctx, make([]Event, 2*keepEvents)); err != nil {
		t.Fatal(err)
	}
	last := int64(25 + 2*keepEvents)
	events := read()
	if events[len(events)-1].N != last {
		t.Errorf("the last one has number %d, want %d", events[len(events)-1].N, last)
	}
	fresh, err := newEventLog(b.repo, "main").read()
	if err != nil || len(fresh) != keepEvents || fresh[len(fresh)-1].N != last {
		t.Errorf("someone new reads %d events: %v", len(fresh), err)
	}
}
