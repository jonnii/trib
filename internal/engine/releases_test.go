package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

func (f *fixture) releases() []Release {
	f.t.Helper()
	reader, err := OpenReader(f.repo.Dir, f.local)
	if err != nil {
		f.t.Fatal(err)
	}
	r, err := reader.SharedReleases(f.t.Context(), "main", "production", 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return r.Releases
}

func shas(changes []Change) (all []string) {
	for _, c := range changes {
		all = append(all, c.SHA)
	}
	return all
}

func TestReleases(t *testing.T) {
	a, _, _, _, first := withDeploys(t)
	at := []string{first}
	commit := func(file, message string) {
		a.write(file, message)
		a.git("add", ".")
		a.git("commit", "-q", "-m", message)
		at = append(at, a.git("rev-parse", "HEAD"))
	}
	commit("one", "add one")
	commit("two", "add two\n\nCo-Authored-By: Robot <r@localhost>")
	commit("one", "undo one\n\n"+revertTrailer+": "+at[1])
	commit("three", "add three")
	a.git("push", "-q", "origin", "main")

	gone := strings.Repeat("e", 40)
	var rep PromotionReport
	for i, p := range []struct {
		from, to string
		state    PromotionState
	}{
		{"", at[0], PromotionStateDone},
		{gone, at[0], PromotionStateDone},
		{at[0], at[3], PromotionStateDone},
		{at[3], at[4], PromotionStateRefused},
		{at[3], at[4], PromotionStateFailed},
		{at[3], at[2], PromotionStateDone},
		{at[2], at[4], PromotionStateDone},
		{at[4], at[4], PromotionStateDone},
	} {
		rep.Past = append([]Promotion{{ID: fmt.Sprint(i), From: p.from, Commit: p.to, By: "ann", State: p.state, Accepted: time.Now()}}, rep.Past...)
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.repo.publish(t.Context(), protocol.Done+"production", string(data), true); err != nil {
		t.Fatal(err)
	}
	a.git("tag", "-f", "env/production", at[4])
	a.git("push", "-qf", "origin", "env/production")

	got := a.releases()
	want := []struct {
		id               string
		brought, removed []string
		runs             bool
		unknown          string
	}{
		{"7", nil, nil, true, ""},
		{"6", []string{at[4], at[3]}, nil, false, ""},
		{"5", nil, []string{at[3]}, false, ""},
		{"4", []string{at[4]}, nil, false, ""},
		{"2", []string{at[3], at[2], at[1]}, nil, false, ""},
		{"1", nil, nil, false, "eeeeeeee isn't in this repository any more"},
		{"0", nil, nil, false, "it wasn't known what ran there before"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d releases: %+v", len(got), got)
	}
	for i, w := range want {
		r := got[i]
		if r.ID != w.id || !slices.Equal(shas(r.Changes), w.brought) || !slices.Equal(shas(r.Removed), w.removed) || r.Runs != w.runs || r.Unknown != w.unknown || r.Hotfix || r.Changes == nil || r.Removed == nil {
			t.Errorf("release %s: got %+v, want %+v", w.id, r, w)
		}
	}
	all := got[4].Changes
	if c := all[1]; c.Title != "add two" || !slices.Contains(c.Made, "Robot") || !slices.Equal(c.Files, []string{"two"}) || c.Added == 0 {
		t.Errorf("change: %+v", c)
	}
	// It came and went between the two promotions.
	if !strings.Contains(all[2].Gone, "reverted in") || got[1].Changes[1].Gone != "" {
		t.Errorf("gone: %q, %q", all[2].Gone, got[1].Changes[1].Gone)
	}

	some, err := a.Releases(a.Here("main"), "production", 2)
	if err != nil || len(some.Releases) != 2 || some.Older != 5 {
		t.Errorf("got %+v, %v", some, err)
	}
	if none, err := a.Releases(a.Here("main"), "staging", 2); err != nil || none.Releases == nil || len(none.Releases) != 0 {
		t.Errorf("got %+v, %v", none, err)
	}
}

func TestLimitedReleaseComparison(t *testing.T) {
	a := newFixture(t)
	base := a.git("rev-parse", "HEAD")
	for _, file := range []string{"first", "second", "third"} {
		a.write(file, file)
		a.git("commit", "-qm", file)
	}
	line, err := a.repo.mainline("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, move := range []step{a.repo.step(base, line[0], line), a.repo.step(line[0], base, line)} {
		on, err := a.repo.stretch(line, []step{move}, 2)
		if err != nil {
			t.Fatal(err)
		}
		added, removed, err := a.repo.changed(move, line, on)
		if err != nil {
			t.Fatal(err)
		}
		if move.commit == base {
			added, removed = removed, added
		}
		if on.omitted != 1 || !slices.Equal(shas(added), line[:2]) || len(removed) != 0 {
			t.Errorf("move to %s: got %v, opposite %v, omitted %d", move.commit, shas(added), shas(removed), on.omitted)
		}
	}
}
