package main

import (
	"slices"
	"testing"
	"time"
)

func TestBranchesThatWereNotHandedOver(t *testing.T) {
	a, _ := twoMachines(t)
	start := func(branch, on, file string) {
		a.git("switch", "-q", "-c", branch, on)
		a.write(file, "")
		a.git("commit", "-q", "-m", "add "+file)
		a.git("push", "-q", "origin", branch)
	}
	a.git("fetch", "-q", "origin")
	start("bottom", "origin/main", "one")
	start("middle", "bottom", "two")
	start("top", "middle", "three")
	start("asked", "origin/main", "four")
	start("follows", "asked", "five")
	a.git("switch", "-q", "asked")
	a.handOver()
	old := time.Now().Add(-staleBranch - time.Hour).Format(time.RFC3339)
	a.git("switch", "-q", "-c", "forgotten", "origin/main")
	a.write("six", "")
	a.git("-c", "alias.old=!GIT_COMMITTER_DATE="+old+" git commit -q -m old", "old")
	a.git("push", "-q", "origin", "forgotten")

	type view struct {
		commits int
		on      string
	}
	want := map[string]view{"bottom": {1, ""}, "middle": {2, "bottom"}, "top": {3, "middle"}, "follows": {2, "asked"}}
	found := a.queued().Branches
	for _, b := range found {
		if got := (view{b.Commits, b.On}); got != want[b.Name] {
			t.Errorf("%s = %+v, want %+v", b.Name, got, want[b.Name])
		}
	}
	if len(found) != len(want) {
		t.Errorf("found %+v", found)
	}
	if i := slices.IndexFunc(found, func(b Branch) bool { return b.Name == "top" }); i >= 0 && (found[i].Title != "add three" || found[i].Author != "t") {
		t.Errorf("top = %+v", found[i])
	}
}
