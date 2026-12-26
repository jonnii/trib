package engine

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func (f *fixture) warnings() (lines []string) {
	for line := range strings.Lines(f.out.String()) {
		if strings.HasPrefix(line, "warning: ") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	f.out.Reset()
	return lines
}

func (f *fixture) wantWarnings(want ...string) {
	f.t.Helper()
	said := f.out.String()
	got := f.warnings()
	ok := len(got) == len(want)
	for i := range min(len(got), len(want)) {
		ok = ok && strings.HasPrefix(got[i], "warning: conflicts with "+want[i])
	}
	if !ok {
		f.t.Fatalf("want warnings about %q, said\n%s", want, said)
	}
}

// commitFor is trib commit of what is staged, with warnings.
func (f *fixture) commitFor(target string) error {
	f.t.Helper()
	f.out.Reset()
	t := newTrib(f.repo, f.backend, f.out)
	return t.CommitInSteps(f.t.Context(), CommitOptions{Target: target}, []string{"-m", "work"}, 0, func() *exec.Cmd {
		self, err := os.Executable()
		if err != nil {
			f.t.Fatal(err)
		}
		return exec.Command(self, "commit", "-worker")
	})
}

func TestCommitWarnsOfConflictsUntilTheyAreMerged(t *testing.T) {
	a, b := twoMachines(t)
	b.onTop("theirs", "origin/main", "file")
	b.write("file", "theirs")
	b.git("commit", "-qm", "say more")
	b.git("push", "-q", "origin", "theirs")

	a.git("switch", "-qc", "mine")
	a.write("file", "mine")
	if err := a.commitFor("main"); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	a.wantWarnings("theirs, which isn't handed over yet, in file.")

	b.handOver()
	a.write("other", "")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	a.wantWarnings("theirs, which is in line to land, in file.")

	b.mustTick()
	a.write("other", "more")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	a.wantWarnings("main in file, so it can't land like this. Merge origin/main")

	// The merge that settles it has main as its other parent only once it is committed.
	if _, err := a.repo.git("merge", "-q", "origin/main"); err == nil {
		t.Fatal("no conflict")
	}
	a.write("file", "both")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	a.wantWarnings()
}

func TestCommitWarnsAboutTheSelectedTarget(t *testing.T) {
	a, b := twoMachines(t)
	b.onTop("release", "origin/main", "file")
	b.write("file", "theirs")
	b.git("commit", "-qm", "change release")
	b.git("push", "-q", "origin", "release")

	a.git("switch", "-qc", "mine")
	a.write("file", "mine")
	if err := a.commitFor("release"); err != nil {
		t.Fatal(err)
	}
	a.wantWarnings("release in file, so it can't land like this. Merge origin/release")
}

func TestLandWarnsOnceWhenItHandsWorkOver(t *testing.T) {
	a, b := twoMachines(t)
	b.onTop("theirs", "origin/main", "file")
	b.write("file", "theirs")
	b.git("commit", "-qm", "say more")
	b.git("push", "-q", "origin", "theirs")
	a.work("mine", "file", "mine")
	a.handOver()
	a.wantWarnings("theirs, which isn't handed over yet")
	a.handOver()
	a.wantWarnings()
	if q := a.queued(); len(q.Requests) != 1 {
		t.Fatalf("the warning kept it from being handed over: %+v", q.Requests)
	}
}

func TestAStackIsOneWarning(t *testing.T) {
	a, b := twoMachines(t)
	b.onTop("bottom", "origin/main", "file")
	b.write("file", "theirs")
	b.git("commit", "-qm", "say more")
	b.git("push", "-q", "origin", "bottom")
	b.onTop("middle", "bottom", "two")
	b.onTop("top", "middle", "three")
	a.work("mine", "file", "mine")
	a.write("three", "mine")
	a.git("commit", "-qm", "more")
	a.git("push", "-q", "origin", "mine")
	a.handOver()
	// The top one has a conflict of its own too.
	got := strings.Join(a.warnings(), "\n")
	if strings.Count(got, "warning: ") != 1+strings.Count(got, "with top,") || strings.Count(got, "in file.") != 1 || !strings.Contains(got, "with bottom,") {
		t.Fatalf("said\n%s", got)
	}
}

func TestWarningsLeaveOutARewrittenBranchsOwnStack(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("base", "origin/main", "one")
	a.write("one", "first")
	a.git("commit", "-qam", "say more")
	a.git("push", "-q", "origin", "base")
	a.onTop("top", "base", "two")
	b.says(`{"branches":[{"name":"top","on":"base"},{"name":"base","on":"main"}]}`)
	a.handOver()
	b.mustTick()
	a.git("switch", "-q", "base")
	a.write("one", "rewritten")
	a.git("commit", "-qa", "--amend", "-m", "again")
	a.git("push", "-qf", "origin", "base")
	a.out.Reset()
	a.handOver()
	a.wantWarnings()
	a.git("switch", "-q", "top")
	a.write("three", "")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	a.wantWarnings("base, which this is built on and which changed, in one. Restack")
}

func TestCommitGoesOnWithoutTheRemote(t *testing.T) {
	a, _ := twoMachines(t)
	a.git("switch", "-qc", "mine")
	a.git("remote", "set-url", "origin", a.repo.Dir+"/gone")
	a.write("file", "mine")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	if out := a.out.String(); !strings.Contains(out, "didn't look for conflicts") || strings.Contains(out, "gone") {
		t.Errorf("said\n%s", out)
	}
}

func TestCommitWithoutARemoteSaysNothingOfConflicts(t *testing.T) {
	f := newFixture(t)
	f.write("file", "")
	if err := f.commitFor("main"); err != nil || strings.Contains(f.out.String(), "conflicts") {
		t.Errorf("%v\n%s", err, f.out)
	}
}

func TestCommitDoesNotCompareAHotfixWithMain(t *testing.T) {
	a, b := twoMachines(t)
	b.work("theirs", "file", "theirs")
	b.handOver()
	b.mustTick()
	a.git("switch", "-qc", "fix")
	a.git("config", "branch.fix."+hotfixSetting, "production")
	a.write("file", "mine")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	a.wantWarnings()
}

// Many branches with the same conflict don't fill the screen.
func TestWarningsNameAFewBranches(t *testing.T) {
	a, b := twoMachines(t)
	for name := range strings.FieldsSeq("a b c d e f g") {
		b.work(name, "file", name)
		b.git("push", "-q", "origin", name)
	}
	a.work("mine", "file", "mine")
	a.handOver()
	got := a.warnings()
	if len(got) != warnLines+1 || !strings.Contains(got[warnLines], "with 2 more branches") {
		t.Fatalf("said %q", got)
	}
}
