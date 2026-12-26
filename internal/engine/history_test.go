package engine

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	a, b := twoMachines(t)
	began := time.Now().Add(-time.Minute)
	for _, name := range []string{"first", "second"} {
		a.onTop(name, "origin/main", name)
		a.handOver()
		b.mustTick()
	}
	a.wantLanded("first second")
	head := a.git("rev-parse", "origin/main")
	t.Run("history", func(t *testing.T) {
		h, err := a.History("main", head)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Landings) != 2 || len(h.Checks) == 0 || h.Failed == nil {
			t.Fatalf("%+v", h)
		}
		last := h.Landings[1]
		if last.Commit != head || last.Title != a.git("log", "-1", "--format=%s", "second", "--") || last.Run == "" || time.Since(last.Time) > time.Hour {
			t.Errorf("%+v", last)
		}
		if p := last.Phases; p == nil || p.Approval+p.Queue+p.Again+p.Checks < last.Seconds-.001 {
			t.Errorf("%+v of %v", p, last.Seconds)
		}
		for name := range last.Ran {
			if !slices.Contains(h.Checks, name) {
				t.Errorf("ran %v, of %v", slices.Collect(maps.Keys(last.Ran)), h.Checks)
			}
		}
	})
	t.Run("away", func(t *testing.T) {
		s, err := a.Snapshot(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		got, err := a.Away("main", s, began, time.Now().Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Landed) != 2 || got.Landed[0].Commit != head || got.Landed[0].Person == "" || !got.From.Equal(began) {
			t.Errorf("%+v", got)
		}
		if got, err = a.Away("main", s, began.Add(-30*24*time.Hour), began); err != nil || len(got.Landed) > 0 || got.From.Before(began.Add(-historyTime-time.Minute)) {
			t.Errorf("%+v, %v", got, err)
		}
	})
}
