package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

func (f *fixture) start(title string) {
	f.t.Helper()
	if err := f.Start(context.Background(), "main", title); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) drop() {
	f.t.Helper()
	if err := f.Drop(context.Background(), "main"); err != nil {
		f.t.Fatal(err)
	}
}

// add commits a file to the current branch and pushes it.
func (f *fixture) add(file string) {
	f.t.Helper()
	f.write(file, "")
	f.git("commit", "-q", "-m", "add "+file)
	f.git("push", "-q", "origin", "HEAD")
}

func (f *fixture) wantBranches(want ...string) {
	f.t.Helper()
	var got []string
	for _, b := range f.queued().Branches {
		got = append(got, b.Name+": "+b.Title+", "+commits(b.Commits))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		f.t.Errorf("branches:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAnnouncedWorkIsOneEntryUntilItLands(t *testing.T) {
	a, b := twoMachines(t)
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "work", "origin/main")
	head := a.git("rev-parse", "HEAD")
	a.write("staged", "")
	a.start("  Show pull\nrequests ")
	if got := a.git("status", "--porcelain"); got != "A  staged" {
		t.Errorf("status = %q, so it touched what was staged", got)
	}
	b.wantBranches("work: Show pull requests, 0 commits")
	if q := b.queued().Branches[0]; q.State != "active" || q.Started == nil {
		t.Errorf("branch = %+v", q)
	}
	if a.git("rev-parse", "HEAD") != head || a.atRemote("refs/heads/work") != head {
		t.Fatal("announcement moved the branch")
	}
	const ref = protocol.Announcements + "work"
	announced := a.atRemote(ref)
	a.start("Show pull requests")
	if announced == "" || a.atRemote(ref) != announced {
		t.Error("announced it twice")
	}
	if err := a.land(); err == nil || !strings.Contains(err.Error(), "nothing on this branch to land") {
		t.Errorf("landing nothing: err = %v", err)
	}

	a.add("one")
	a.add("two")
	b.wantBranches("work: Show pull requests, 2 commits")
	a.handOver()
	if a.atRemote(ref) != "" || a.git("rev-list", "--count", head+"..HEAD") != "2" {
		t.Fatal("announcement survived handover or entered branch history")
	}
	b.wantBranches()
	if q := b.queued().Requests; len(q) != 1 || q[0].Title != "Show pull requests" {
		t.Errorf("requests = %+v", q)
	}
	if err := a.Start(context.Background(), "main", "Something else"); err == nil || !strings.Contains(err.Error(), "still queued") {
		t.Errorf("starting on top of work in line: err = %v", err)
	}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	b.wantBranches()
	if q := b.queued(); len(q.Requests) != 0 || q.Landed[0].Title != "Show pull requests" {
		t.Errorf("queue = %+v", q)
	}

	// The same branch can go on with something else.
	a.start("Something else")
	b.wantBranches("work: Something else, 0 commits")
}

func TestDroppedWorkComesBackWithAPush(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "one", "")
	a.drop()
	if out := a.out.String(); !strings.Contains(out, "nothing to drop") {
		t.Errorf("dropping what nobody sees:\n%s", out)
	}
	a.start("Try something")
	head := a.git("rev-parse", "HEAD")
	a.drop()
	if a.git("rev-parse", "HEAD") != head || a.atRemote("refs/heads/work") != head {
		t.Fatal("dropping work moved the branch")
	}
	b.wantBranches()
	dropped := a.atRemote(protocol.Announcements + "work")
	a.drop()
	if dropped == "" || a.atRemote(protocol.Announcements+"work") != dropped {
		t.Error("dropped it twice")
	}
	a.add("two")
	b.wantBranches("work: Try something, 2 commits")
	a.drop()
	a.start("Try something")
	b.wantBranches("work: Try something, 2 commits")

	// It also takes work out of the line.
	a.handOver()
	a.drop()
	if q := b.queued(); len(q.Requests)+len(q.Branches) != 0 {
		t.Errorf("queue = %+v", q)
	}
	// Work that nobody announced can be dropped too.
	a.work("other", "three", "")
	a.git("push", "-q", "origin", "other")
	b.wantBranches("other: add three, 1 commit")
	a.drop()
	b.wantBranches()
}

func TestAnnouncementsStayWithTheirBranch(t *testing.T) {
	a, b := twoMachines(t)
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "bottom", "origin/main")
	a.start("The bottom")
	a.add("one")
	a.git("switch", "-q", "-c", "top")
	a.add("two")
	a.git("switch", "-q", "-c", "next")
	a.start("What comes next")
	a.git("switch", "-q", "bottom")
	a.start("The bottom, renamed")

	on := map[string]string{}
	titles := map[string]string{}
	for _, branch := range b.queued().Branches {
		on[branch.Name], titles[branch.Name] = branch.On, branch.Title
	}
	if on["bottom"] != "" || on["top"] != "bottom" || on["next"] != "top" {
		t.Errorf("stacked on %v", on)
	}
	if titles["bottom"] != "The bottom, renamed" || titles["top"] != "add two" || titles["next"] != "What comes next" {
		t.Errorf("titles = %v", titles)
	}
}

func TestWorkGoesQuietAndThenOutOfTheWay(t *testing.T) {
	a, b := twoMachines(t)
	at := func(branch string, age time.Duration) {
		a.git("switch", "-q", "-c", branch, "origin/main")
		when := time.Now().Add(-age).Format(time.RFC3339)
		a.git("-c", "alias.old=!GIT_AUTHOR_DATE="+when+" GIT_COMMITTER_DATE="+when+" git commit -q --allow-empty -m 'Work on "+branch+"' -m 'Trib-Start: "+branch+"'", "old")
		a.git("push", "-q", "origin", branch)
	}
	a.git("fetch", "-q", "origin")
	at("now", time.Minute)
	at("quiet", 3*time.Hour)
	at("asleep", 30*time.Hour)
	at("gone", staleBranch+time.Hour)
	states := map[string]string{}
	for _, branch := range b.queued().Branches {
		states[branch.Name] = branch.State
	}
	if len(states) != 3 || states["now"] != "active" || states["quiet"] != "quiet" || states["asleep"] != "dormant" {
		t.Errorf("states = %v", states)
	}
	// Announcing it again says that somebody is still on it.
	a.git("switch", "-q", "quiet")
	a.start("Work on quiet")
	if q := b.queued().Branches[0]; q.Name != "quiet" || q.State != "active" || time.Since(*q.Started) < time.Hour {
		t.Errorf("branch = %+v", q)
	}
}

func TestStartNeedsABranch(t *testing.T) {
	a, _ := twoMachines(t)
	if err := a.Start(context.Background(), "main", "x"); err == nil || !strings.Contains(err.Error(), "git switch -c") {
		t.Errorf("on main: err = %v", err)
	}
}

func TestStartNeedsARemote(t *testing.T) {
	f := newFixture(t)
	f.git("switch", "-q", "-c", "work")
	if err := f.Start(context.Background(), "main", "x"); err == nil || !strings.Contains(err.Error(), "remote named origin") {
		t.Errorf("without a remote: err = %v", err)
	}
}

func TestAPullRequestKeepsOldWorkInSight(t *testing.T) {
	a, b := withForge(t, "")
	a.git("fetch", "-q", "origin")
	when := time.Now().Add(-staleBranch - time.Hour).Format(time.RFC3339)
	for _, branch := range []string{"asks", "draft"} {
		a.git("switch", "-q", "-c", branch, "origin/main")
		a.write(branch, "")
		a.git("-c", "alias.old=!GIT_COMMITTER_DATE="+when+" git commit -q -m old", "old")
		a.git("push", "-q", "origin", branch)
	}
	b.pulls(adapter.Pull{Branch: "asks", Title: "Look at this"}, adapter.Pull{Branch: "draft", Title: "Not yet", Draft: true})
	b.mustTick()
	if q := a.queued().Branches; len(q) != 1 || q[0].Name != "asks" || q[0].State != "active" || q[0].Pull == nil || q[0].Pull.URL != "https://forge.example/asks" {
		t.Errorf("branches = %+v", q)
	}

}

func TestAnnouncementsWhereOnlyBranchesCanBePushed(t *testing.T) {
	a, b := twoMachines(t)
	a.refuse("refs/trib/announcements/*|refs/trib/requests/*")
	a.git("switch", "-qc", "work")
	head := a.git("rev-parse", "HEAD")
	a.start("Original")
	a.start("Renamed")
	b.wantBranches("work: Renamed, 0 commits")
	a.drop()
	b.wantBranches()
	a.add("file")
	b.wantBranches("work: Renamed, 1 commit")
	a.handOver()
	if a.atRemote("refs/heads/"+protocol.AnnouncementBranches+"work") != "" {
		t.Fatal("announcement left after handover")
	}
	b.mustTick()
	if got := b.queued().Landed[0]; got.Title != "Renamed" || b.git("rev-list", "--count", head+".."+got.Commit) != "2" {
		t.Fatalf("want one change and its merge, got %+v", got)
	}
}

// Cloud sessions can push branches and not delete them.
func TestHandingOverWhereAnnouncementsCannotBeDeleted(t *testing.T) {
	a, b := twoMachines(t)
	a.refuse(`refs/trib/announcements/*|refs/trib/requests/*) exit 1;; esac
case "$1 $3" in refs/heads/` + protocol.AnnouncementBranches + `*" 0000"*`)
	a.git("switch", "-qc", "work")
	a.start("Announced")
	a.add("file")
	a.handOver()
	b.mustTick()
	if got := b.queued().Landed; len(got) != 1 || got[0].Title != "Announced" {
		t.Fatalf("landed %+v", got)
	}
	b.wantBranches()
}

func TestRejectedAnnouncementLeavesBranchAlone(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("work", "file", "")
	head := a.git("rev-parse", "HEAD")
	a.refuse("refs/trib/*|refs/heads/" + protocol.AnnouncementBranches + "*")
	if err := a.Start(t.Context(), "main", "Change"); err == nil || a.atRemote("refs/heads/work") != "" || a.git("rev-parse", "HEAD") != head {
		t.Fatalf("expected atomic rejection, got %v", err)
	}
}
