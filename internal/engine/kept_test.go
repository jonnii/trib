package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// check replaces the fixture's check. In it, LOG stands for the fixture's log.
func (f *fixture) check(command string) {
	f.t.Helper()
	command = strings.ReplaceAll(command, "LOG", f.log)
	f.write("trib.yaml", "checks:\n  good: |\n    "+command+"\nstages:\n  - name: fast\n    checks: [good]\n")
	f.write(".gitignore", "built\n")
	f.git("commit", "-q", "-m", "change the check")
}

func (f *fixture) commit(message string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "-m", message)
}

// logged returns what checks have written to the log since it was last asked.
func (f *fixture) logged() string {
	f.t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil {
		f.t.Fatal(err)
	}
	os.Remove(f.log)
	return strings.TrimSpace(string(data))
}

func TestChecksStartFromWhatTheLastRunLeft(t *testing.T) {
	f := newFixture(t)
	f.write("same", "1\n")
	f.write("changes", "1\n")
	f.write("goes", "1\n")
	f.check("(pwd; ls; cat changes; git rev-parse HEAD; git tag) >> LOG; touch built stray")
	f.git("tag", "v1")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	dir, _, _ := strings.Cut(f.logged(), "\n")
	age := func() time.Time {
		info, err := os.Stat(filepath.Join(dir, "same"))
		if err != nil {
			t.Fatal(err)
		}
		return info.ModTime()
	}
	before := age()

	f.write("changes", "2\n")
	f.git("rm", "-q", "goes")
	f.commit("change")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{dir, "built", "changes", "same", "trib.yaml", "2",
		f.git("rev-parse", "main"), "confidence/fast", "v1"}, "\n")
	if got := f.logged(); got != want {
		t.Errorf("the second run saw:\n%s\nwant:\n%s", got, want)
	}
	if !age().Equal(before) {
		t.Error("rewrote a file that didn't change, so build tools would start over")
	}

	f.clean = true
	f.write("changes", "3\n")
	f.commit("again")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got := f.logged(); strings.Contains(got, "built") || strings.HasPrefix(got, dir+"\n") {
		t.Errorf("a clean run saw what was kept:\n%s", got)
	}
}

func TestKeptFilesCantFailACheck(t *testing.T) {
	f := newFixture(t)
	f.check("echo ran >> LOG; test ! -e built && touch built && test ! -e broken")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.write("a", "")
	f.commit("a")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "passed without them") {
		t.Errorf("doesn't say why it ran twice:\n%s", f.out)
	}
	if f.runs() != 3 {
		t.Errorf("ran %d times, want 3", f.runs())
	}
	if s, err := f.snapshot("main", "main", false); err != nil || len(s.Stages[0].Flaky) != 1 || s.Stages[0].Flaky[0].Output == "" {
		t.Errorf("doesn't record that it failed first: %+v, %v", s, err)
	}
	// Those files are gone now, so this starts from nothing and once is enough.
	f.write("broken", "")
	f.commit("break it")
	if err := f.run(); err == nil {
		t.Error("a broken commit passed")
	}
	if f.runs() != 4 {
		t.Errorf("ran %d times, want 4", f.runs())
	}
}

func TestAFailureKeepsWhatWasBuilt(t *testing.T) {
	f := newFixture(t)
	f.check("test -e built && echo warm >> LOG || echo cold >> LOG; touch built; test ! -e broken")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.write("broken", "")
	f.commit("break it")
	if err := f.run(); err == nil {
		t.Error("a broken commit passed")
	}
	f.git("rm", "-q", "broken")
	f.write("a", "")
	f.commit("fix it")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Fields(f.logged()), "cold warm cold warm"; strings.Join(got, " ") != want {
		t.Errorf("runs were %s, want %s", got, want)
	}
}

func TestNothingIsKeptFromAnInterruptedRun(t *testing.T) {
	f := newFixture(t)
	job := Job{Check: "a", Command: "ls; touch built; test ! -e slow || sleep 60", Commit: f.git("rev-parse", "main"), Keep: true}
	run := func(ctx context.Context) string {
		var out bytes.Buffer
		if _, err := f.backend.Run(ctx, job, &out); err != nil && ctx.Err() == nil {
			t.Fatal(err)
		}
		return out.String()
	}
	run(context.Background())
	if got := run(context.Background()); strings.Contains(got, "built") {
		t.Errorf("a file git doesn't ignore was kept:\n%s", got)
	}
	f.write(".gitignore", "built\n")
	f.write("slow", "")
	f.git("commit", "-q", "-m", "slow")
	job.Commit = f.git("rev-parse", "main")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	run(ctx)
	f.git("rm", "-q", "slow")
	f.commit("fast")
	job.Commit = f.git("rev-parse", "main")
	if got := run(context.Background()); strings.Contains(got, "built") {
		t.Errorf("started from an interrupted run:\n%s", got)
	}
	if got := run(context.Background()); !strings.Contains(got, "built") {
		t.Errorf("didn't start from the finished run:\n%s", got)
	}
}

func TestRunsOfOneCheckDontShareACheckout(t *testing.T) {
	f := newFixture(t)
	job := Job{Check: "a", Command: "test ! -e busy && touch busy && sleep 0.5 && rm busy", Commit: f.git("rev-parse", "main"), Keep: true}
	done := make(chan Result)
	for range 2 {
		go func() {
			res, err := newLocal(f.repo, 1).Run(context.Background(), job, discard{})
			if err != nil {
				t.Error(err)
			}
			done <- res
		}()
	}
	for range 2 {
		if res := <-done; !res.Passed || res.Note != "" {
			t.Errorf("got %+v", res)
		}
	}
}

// A shallow clone is what most cloud machines start from.
func TestKeepingWorksInAShallowClone(t *testing.T) {
	f := newFixture(t)
	f.write("a", "")
	f.git("commit", "-q", "-m", "second")
	dir := filepath.Join(t.TempDir(), "clone")
	f.git("clone", "-q", "--depth=1", "file://"+f.repo.Dir, dir)
	repo := Repo{Dir: dir}
	job := Job{Check: "a", Command: "git log --oneline | wc -l; git config remote.origin.url", Commit: f.git("rev-parse", "main"), Keep: true}
	var out bytes.Buffer
	res, err := newLocal(repo, 1).Run(context.Background(), job, &out)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(out.String()); !res.Passed || res.Note != "" || len(got) != 2 || got[0] != "1" || got[1] != "file://"+f.repo.Dir {
		t.Errorf("got %+v\n%s", res, out.String())
	}
}

func TestACheckoutThatCantBeKeptIsNoReasonToStop(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.repo.Dir, ".git", "trib"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "couldn't keep its checkout") {
		t.Errorf("doesn't say that it kept nothing:\n%s", f.out)
	}
}

func TestACleanCheckCatchesAPassThatOnlyKeptFilesExplain(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		// Passes whenever something was built before, broken or not.
		a.check("echo ran >> LOG; test -e built || test ! -e broken && touch built")
		a.git("push", "-q", "origin", "main")
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		// Something was built on the other machine too.
		if res, err := a.backend.Run(context.Background(), Job{Check: "good", Command: a.command(), Commit: "main", Keep: true}, discard{}); err != nil || !res.Passed {
			t.Fatal(res, err)
		}
		a.push("broken")
		b.schedule.interval = time.Millisecond
		stop := b.watch()
		bad := a.git("rev-parse", "main")
		eventually(t, "the bad pass is caught", func() bool {
			c := a.see().Clean
			return c != nil && c.Commit == bad && len(c.Failed) == 1
		})
		if a.sharedTag() != bad {
			t.Error("the broken commit was meant to pass at first")
		}

		// From here on it has to pass from nothing, and evidence doesn't help.
		a.write("other", "")
		if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "other"}); err == nil {
			t.Fatal("the other machine still trusted its kept files")
		}
		a.git("commit", "-q", "-m", "other", "--trailer", trailer("good", evidenceKey(a.git("write-tree"), a.command()), time.Second, ""))
		a.git("push", "-q", "origin", "main")
		eventually(t, "the next commit fails", func() bool { return a.see().State == "failed" })

		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "fix")
		a.git("push", "-q", "origin", "main")
		eventually(t, "the fix is verified", func() bool { return a.sharedTag() == a.git("rev-parse", "main") })
		eventually(t, "the check is trusted again", func() bool { return len(a.see().Clean.Failed) == 0 })

		// What was kept back then is gone, so it can't do that twice.
		a.write("more", "")
		a.push("broken")
		eventually(t, "the same mistake is caught at once", func() bool { return a.see().State == "failed" })
		a.git("rm", "-q", "broken", "more")
		a.git("commit", "-q", "-m", "fix again")
		a.git("push", "-q", "origin", "main")
		eventually(t, "that is verified too", func() bool { return a.sharedTag() == a.git("rev-parse", "main") })

		// Exactly the files of the bad commit, with its evidence, in another process.
		stop()
		b.Trib = newTrib(b.repo, b.backend, b.out)
		b.schedule.interval = time.Hour
		stop = b.watch()
		a.git("rm", "-q", "other")
		a.write("broken", "")
		key := evidenceKey(a.git("write-tree"), a.command())
		if key != evidenceKey(a.git("rev-parse", bad+"^{tree}"), a.command()) {
			t.Fatal("these aren't the same files")
		}
		a.git("commit", "-q", "-m", "the same files", "--trailer", trailer("good", key, time.Second, ""))
		a.git("push", "-q", "origin", "main")
		eventually(t, "disproved evidence doesn't come back", func() bool { return a.see().State == "failed" })
		stop()
		if a.sharedTag() == a.git("rev-parse", "main") {
			t.Error("it passed at first")
		}
	}, a, b)
}

func TestACleanCheckGivesWay(t *testing.T) {
	a, b := twoMachines(t)
	hold := a.log + ".hold"
	// Never ends once it is held, except on the last commit.
	a.check("echo ran >> LOG; while test -e " + hold + " && ! test -e two; do sleep 0.02; done")
	a.push("one")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b.schedule.interval = time.Hour
	stop := b.watch()
	eventually(t, "it is checked from nothing", func() bool { return a.runs() == 2 })
	a.push("two")
	two := a.git("rev-parse", "main")
	eventually(t, "the next commit is verified", func() bool { return a.sharedTag() == two })
	eventually(t, "that one is checked from nothing instead", func() bool { c := a.see().Clean; return c != nil && c.Commit == two })
	stop()
	if out := b.out.String(); strings.Count(out, "has to wait") != 1 || strings.Contains(out, "couldn't") {
		t.Errorf("didn't give way as it should:\n%s", out)
	}
}

func TestACleanCheckGivesWayForSoLong(t *testing.T) {
	f := newFixture(t)
	stopped := 0
	f.schedule.interval = time.Hour
	try := func(putOff time.Time) {
		f.schedule.running.Store(true)
		f.schedule.cancel, f.schedule.deferredSince = func() { stopped++ }, putOff
		f.giveWay()
	}
	try(time.Time{})
	if stopped != 1 || f.schedule.deferredSince.IsZero() {
		t.Fatal("didn't give way")
	}
	try(time.Now().Add(-time.Minute))
	if stopped != 2 {
		t.Error("didn't give way again")
	}
	try(time.Now().Add(-2 * time.Hour))
	if stopped != 2 {
		t.Error("gave way for longer than it should")
	}
}

func (f *fixture) command() string {
	f.t.Helper()
	config, err := f.repo.config("main")
	if err != nil {
		f.t.Fatal(err)
	}
	return config.Checks["good"].Run
}

func TestKeptFilesCantGetACommitReverted(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		// Fails whenever an earlier run left something, whatever is in the commit.
		a.check("echo ran >> LOG; test ! -e built && touch built")
		a.git("push", "-q", "origin", "main")
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		b.reverts = true
		stop := b.watch()
		for _, file := range []string{"one", "two"} {
			a.push(file)
			eventually(t, "the commit is verified", func() bool { return a.sharedTag() == a.git("rev-parse", "main") })
		}
		stop()
		if out := b.out.String(); strings.Contains(out, "FAIL") || strings.Contains(out, "finding what broke") || strings.Contains(out, "making sure") {
			t.Errorf("blamed a commit for what an earlier run left:\n%s", out)
		}
	}, a, b)
}
