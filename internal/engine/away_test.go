package engine

import (
	"reflect"
	"testing"
	"time"
)

func (d *day) back(m float64, name, title, why string) {
	d.add(m, Event{Kind: WorkReturned, Branch: name, Commit: name + "-sha", Title: title, By: "ann", Why: why})
}

func TestAwaySaysWhatWasFixed(t *testing.T) {
	d := &day{}
	const conflict = "conflicts with main at 0001ab12 in a.go"
	d.back(5, "before", "Back before", conflict)
	d.back(12, "twice@1234abcd", "Back twice", conflict)
	d.back(14, "twice", "Back twice", conflict)
	d.land(16, 1, "twice")
	d.back(18, "failed", "Failed", "test failed")
	d.back(19, "open", "Still back", conflict)
	d.back(19, "dropped", "Dropped", conflict)
	d.add(20, Event{Kind: WorkDropped, Branch: "dropped"})
	d.land(21, 1, "before", "failed", "dropped", "fine")
	d.back(22, "twice", "Back twice", conflict)
	d.land(23, 1, "twice")
	d.back(24, "late", "Landed too late", conflict)
	d.land(31, 1, "late")
	want := []FixedWork{
		{Title: "Back twice", By: "ann", Times: 3, Conflict: true, Back: minute(12), Landed: minute(23)},
		{Title: "Back before", By: "ann", Times: 1, Conflict: true, Back: minute(5), Landed: minute(21)},
		{Title: "Failed", By: "ann", Times: 1, Back: minute(18), Landed: minute(21)},
	}
	if got := awayOf(d.events, nil, quietLimit, minute(10), minute(30)).Fixed; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestAwaySaysWhenNothingLanded(t *testing.T) {
	d := &day{}
	d.hand(0, "a")
	d.land(5, 1, "a") // then there is nothing to land for an hour
	d.hand(65, "b")
	d.land(93, 1, "b")
	d.hand(94, "c")
	d.land(100, 1, "c")
	d.hand(101, "d") // and this still waits
	got := awayOf(d.events, []Request{waits(101, "d")}, quietLimit, minute(70), minute(130)).Paused
	if want := []Pause{{minute(65), minute(93)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := awayOf(d.events, nil, quietLimit, minute(94), minute(130)).Paused; len(got) > 0 {
		t.Errorf("%v was before", got)
	}
}

func TestAwaySaysWhichHotfixesWentOut(t *testing.T) {
	d := &day{}
	d.add(1, Event{Kind: HotfixLanded, Stage: "production", Commit: "fix", Title: "Let people log in"})
	d.add(3, Event{Kind: EnvironmentChanged, Stage: "production", Commit: "fix"})
	d.add(4, Event{Kind: EnvironmentChanged, Stage: "production", Commit: "other"})
	want := []HotfixOut{{"Let people log in", "production", minute(3)}}
	if got := awayOf(d.events, nil, quietLimit, minute(2), minute(9)).Hotfixes; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAwayListsLandingsFromTheCommits(t *testing.T) {
	a, b := twoMachines(t)
	began := time.Now().Add(-time.Minute)
	for _, name := range []string{"first", "second"} {
		a.onTop(name, "origin/main", name)
		a.handOver()
		b.mustTick()
	}
	a.wantLanded("first second")
	s, err := a.Snapshot(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Away("main", s, began, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Landed) != 2 || got.Landed[0].Commit != a.git("rev-parse", "origin/main") || got.Landed[0].Person == "" || !got.From.Equal(began) {
		t.Errorf("%+v", got)
	}
	if got, err = a.Away("main", s, began.Add(-30*24*time.Hour), began); err != nil || len(got.Landed) > 0 || got.From.Before(began.Add(-historyTime-time.Minute)) {
		t.Errorf("%+v, %v", got, err)
	}
}
