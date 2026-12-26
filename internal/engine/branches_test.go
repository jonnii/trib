package engine

import (
	"context"
	"fmt"
	"maps"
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
	a.write("api/users/admin/list", "")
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
	if q := s.Queue; len(q.Branches) != 1 || !slices.Equal(q.Branches[0].Folders, []string{"api/users"}) {
		t.Errorf("branches = %+v", q.Branches)
	}
}

func TestExtentOfWork(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("bottom", "web/page", "1\n2\n3\n")
	config, err := a.repo.config("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	check := config.Stages[0].Checks[0]
	prove := func() {
		in, err := a.input(plannedCheck{name: check, Check: config.Checks[check]}, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		a.git("commit", "-q", "--amend", "-m", "proven\n\n"+trailer(check, in.key(plannedCheck{Check: config.Checks[check]}), time.Second, ""))
	}
	prove()
	a.git("push", "-q", "-f", "origin", "bottom")
	a.git("switch", "-q", "-c", "top")
	a.git("mv", "web/page", "web/pages")
	a.write("web/pages", "1\n2\n3\n4\n")
	a.git("commit", "-q", "-am", "rename it")
	a.git("push", "-q", "origin", "top")
	a.git("switch", "-q", "-c", "nothing", "bottom")
	a.git("commit", "-q", "--allow-empty", "-m", "nothing yet")
	a.git("push", "-q", "origin", "nothing")
	s, err := a.Snapshot(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range s.Queue.Branches {
		got[b.Name] = fmt.Sprint(b.Lines, b.Folders, b.Passed)
	}
	want := map[string]string{"bottom": fmt.Sprint(3, []string{"web"}, []string{check}), "top": "1 [web] []", "nothing": "0 [] []"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestExtentUsesNearestInheritedEvidence(t *testing.T) {
	a := newFixture(t)
	a.withParts(parts)
	a, _ = shareFixture(t, a)
	a.work("bottom", "web/page", "web")
	config, err := a.repo.config("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	check := plannedCheck{name: "web", Check: config.Checks["web"]}
	in, err := a.input(check, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	proof := trailer("web", in.key(check), time.Second, "")
	a.git("commit", "-q", "--amend", "-m", "first proof\n\n"+proof)
	first := a.git("rev-parse", "HEAD")

	a.git("switch", "-qc", "middle")
	a.write("api/page", "api")
	a.git("commit", "-qm", "change API")
	a.git("switch", "-qc", "top")
	a.write("api/other", "api")
	a.git("commit", "-qm", "record proof again\n\n"+proof)
	latest := a.git("rev-parse", "HEAD")
	a.git("push", "-q", "origin", "bottom", "middle", "top")

	want := map[string]string{"bottom": first, "middle": first, "top": latest}
	for _, branch := range a.queued().Branches {
		if got := branch.Evidence["web"]; got != want[branch.Name] {
			t.Errorf("%s: web evidence = %q, want %q", branch.Name, got, want[branch.Name])
		}
		delete(want, branch.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing branches: %v", want)
	}
}

func TestManyBranchesAllShow(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("base", "file", "")
	var history fixtureHistory
	parent := "refs/heads/base"
	refs := []string{"push", "-q", "origin"}
	for i := range 60 {
		ref := fmt.Sprintf("refs/heads/work-%d", i)
		history.commit(ref, parent, fmt.Sprint("change ", i))
		refs = append(refs, ref)
		parent = ref
	}
	history.store(a)
	a.git(refs...)
	if found := a.queued().Branches; len(found) != 60 {
		t.Errorf("found %d branches, want 60", len(found))
	}
}

func TestBranchAndTagShareName(t *testing.T) {
	a, _ := twoMachines(t)
	old := a.git("rev-parse", "HEAD")
	a.push("new")
	want := a.git("rev-parse", "HEAD")
	for _, name := range []string{"main", "origin/main"} {
		a.git("tag", name, old)
		a.local = name == "main"
		if got, err := a.repo.commands().CurrentBranch(t.Context()); err != nil || got != "main" {
			t.Fatalf("current branch = %q, %v", got, err)
		}
		s, err := a.Snapshot(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		if s.Branch != name || s.Commits[0].SHA != want {
			t.Errorf("got %s at %s, want %s at %s", s.Branch, s.Commits[0].SHA, name, want)
		}
	}
}
