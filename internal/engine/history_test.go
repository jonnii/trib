package engine

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	a, b := twoMachines(t)
	for _, name := range []string{"first", "second"} {
		a.onTop(name, "origin/main", name)
		a.handOver()
		b.mustTick()
	}
	a.wantLanded("first second")
	h, err := a.History("main", a.git("rev-parse", "origin/main"))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Landings) != 2 || len(h.Checks) == 0 || h.Failed == nil {
		t.Fatalf("%+v", h)
	}
	last := h.Landings[1]
	if last.Commit != a.git("rev-parse", "origin/main") || last.Title != a.git("log", "-1", "--format=%s", "second", "--") || last.Run == "" || time.Since(last.Time) > time.Hour {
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
}
