package engine

import (
	"math"
	"reflect"
	"testing"
)

func TestInvalidEventListEdits(t *testing.T) {
	for _, e := range []edit{
		{At: []any{0.5}},
		{At: []any{1e30}},
		{Splice: &splice{From: 1, Cut: math.MaxInt}},
	} {
		if _, err := e.make([]any{"only"}); err == nil {
			t.Errorf("accepted invalid list edit %+v", e)
		}
	}
}

// Reports must agree whether a reader catches up one commit at a time or all at once.
func FuzzEventReplay(f *testing.F) {
	f.Add(`[{"n":1,"changes":{"q":[{"to":["a"]}]}}]`, `[{"n":2,"changes":{"q":[{"at":[0],"to":"b"}]}}]`)
	f.Add(`[{"n":5,"kind":"unknown"}]`, `[{"n":1,"kind":"noted"}]`)
	f.Fuzz(func(t *testing.T, a, b string) {
		batch, err := parseEvents([]string{a, b})
		if err != nil {
			return
		}
		all, one := newEventHistory(), newEventHistory()
		err = all.take(batch)
		for _, data := range []string{a, b} {
			events, parseErr := parseEvents([]string{data})
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			if applyErr := one.take(events); applyErr != nil {
				if err == nil {
					t.Fatalf("only incremental replay failed: %v", applyErr)
				}
				return
			}
		}
		if err != nil || all.last != one.last || !reflect.DeepEqual(all.state, one.state) {
			t.Fatalf("batch state %v, incremental state %v, error %v", all.state, one.state, err)
		}
	})
}
