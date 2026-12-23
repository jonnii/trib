package engine

import (
	"context"
	"fmt"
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

func TestFoldersThatWorkTouches(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("bottom", "web/page", "")
	a.write("notes", "")
	a.write("d\u00e9p\u00f4t/x", "")
	a.git("add", ".")
	a.git("commit", "-q", "-m", "more")
	a.handOver()
	a.git("switch", "-q", "-c", "top")
	a.write("api/users/list", "")
	a.git("add", ".")
	a.git("commit", "-q", "-m", "list the users")
	a.git("push", "-q", "origin", "top")
	s, err := a.Snapshot(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if q := s.Queue; len(q.Requests) != 1 || !slices.Equal(q.Requests[0].Folders, []string{".", "d\u00e9p\u00f4t", "web"}) {
		t.Errorf("requests = %+v", q.Requests)
	}
	if q := s.Queue; len(q.Branches) != 1 || !slices.Equal(q.Branches[0].Folders, []string{"api"}) {
		t.Errorf("branches = %+v", q.Branches)
	}
}

func TestManyBranchesAllShow(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("work-0", "file", "")
	refs := []string{"push", "-q", "origin"}
	for i := range 60 {
		a.git("commit", "-q", "--allow-empty", "-m", fmt.Sprint("change ", i))
		refs = append(refs, fmt.Sprintf("%s:refs/heads/work-%d", a.git("rev-parse", "HEAD"), i))
	}
	a.git(refs...)
	if found := a.queued().Branches; len(found) != 60 {
		t.Errorf("found %d branches, want 60", len(found))
	}
}
