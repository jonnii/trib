package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two parts, each with a check of its own. Both fail on a file named broken that
// they can see, and log their name.
const parts = `checks:
  web:
    run: echo web >> LOG; ! find . -name broken | grep .
    files: [web]
  api:
    run: echo api >> LOG; ! find . -name broken | grep .
    files: ["api/**", "!api/docs"]
stages:
  - name: fast
    checks: [web, api]
`

// withParts makes the fixture's checks those of a config, in which LOG stands for its log.
func (f *fixture) withParts(config string) {
	f.t.Helper()
	f.write("trib.yaml", strings.ReplaceAll(config, "LOG", f.log))
	f.write("web/a", "")
	f.write("api/a", "")
	f.write("api/docs/a", "")
	f.git("commit", "-q", "-m", "parts")
}

// ran returns the checks that ran since it was last asked, by name.
func (f *fixture) ran() string {
	f.t.Helper()
	data, _ := os.ReadFile(f.log)
	os.Remove(f.log)
	names := strings.Fields(string(data))
	slices.Sort(names)
	return strings.Join(names, " ")
}

func TestAChangeRunsOnlyTheChecksThatSeeIt(t *testing.T) {
	f := newFixture(t)
	f.withParts(parts)
	f.write("web/b", "")
	for _, step := range []struct{ file, ran string }{
		{"readme", "api web"},
		{"web/c", "web"},
		{"api/docs/b", ""},
		{"api/b", "api"},
		{"elsewhere", ""},
	} {
		f.write(step.file, "")
		if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", step.file}); err != nil {
			t.Fatal(step.file, err)
		}
		if got := f.ran(); got != step.ran {
			t.Errorf("%s ran %q, want %q", step.file, got, step.ran)
		}
	}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got := f.ran(); got != "" {
		t.Errorf("ran %q again", got)
	}
	f.wantTag("main")
}

func TestACheckSeesOnlyTheFilesItDeclares(t *testing.T) {
	f := newFixture(t)
	f.withParts(`checks:
  web:
    run: git ls-files >> LOG; git log --format=%P >> LOG
    files: ["web/**/*.ts", "!web/old"]
stages: [{name: fast, checks: [web]}]
`)
	for _, name := range []string{".gitignore", ".gitattributes", "web/.gitignore", "api/.gitignore", "web/a.ts", "web/ü b/c.ts", "web/old/d.ts", "e.ts"} {
		f.write(name, "")
	}
	f.git("commit", "-q", "-m", "files")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got, want := f.logged(), ".gitattributes\n.gitignore\nweb/.gitignore\nweb/a.ts\n\"web/\\303\\274 b/c.ts\""; got != want {
		t.Errorf("saw:\n%s\nwant:\n%s", got, want)
	}
}

func TestAPatternThatMatchesNothingIsNotTrusted(t *testing.T) {
	f := newFixture(t)
	f.withParts(strings.Replace(parts, "files: [web]", "files: [web, wbe]", 1))
	f.write("api/docs/broken", "")
	if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", "break"}); err == nil {
		t.Error("the web check didn't get all files")
	}
	if !strings.Contains(f.out.String(), `nothing matches "wbe" in its files, so it got all of them`) {
		t.Errorf("doesn't say what is wrong:\n%s", f.out)
	}
}

func TestBlameSkipsCommitsThatTheCheckCannotSee(t *testing.T) {
	f := newFixture(t)
	f.withParts(parts)
	out := f.batch("web/b", "web/broken", "api/b", "x", "y", "z")
	if want := "web: broken by " + short(f.git("rev-parse", "main~4")); !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
	// Both once before the batch and once after it, then web on the two commits that
	// it could be, and again on both to make sure.
	if got := f.ran(); strings.Count(got, "api") != 2 || strings.Count(got, "web") > 6 {
		t.Errorf("ran %s", got)
	}
}

func TestBlameSparesABatchThatTheCheckCannotSee(t *testing.T) {
	f := newFixture(t)
	f.withParts(strings.Replace(parts, "echo web", "test ! -e LOG.down || exit 1; echo web", 1))
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.Trib = newTrib(f.repo, f.backend, f.out) // forget that it passed
	if err := os.WriteFile(f.log+".down", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"api/b", "x", "y"} {
		f.write(file, "")
		f.git("commit", "-q", "-m", file)
	}
	if err := f.run(); err == nil {
		t.Fatal("it passed")
	}
	if out := f.out.String(); strings.Contains(out, "broken by") || !strings.Contains(out, "nothing in this batch broke it") {
		t.Errorf("blamed a commit that the check can't see:\n%s", out)
	}
}

func TestWorkInDifferentPartsLandsOnItsOwnEvidence(t *testing.T) {
	a, b := twoMachines(t)
	a.withParts(parts)
	a.git("push", "-q", "origin", "main")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"web", "api"} {
		a.git("switch", "-q", "-c", "work-"+part, "main")
		a.write(part+"/new", part)
		if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "change " + part}); err != nil {
			t.Fatal(err)
		}
		a.handOver()
	}
	a.ran()
	// Nobody has seen these two together, but each check has seen all that it can.
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if got := a.files(); !strings.Contains(a.remote("ls-tree", "-r", "--name-only", "main"), "web/new") || len(a.queued().Requests) != 0 {
		t.Errorf("main has %s", got)
	}
	if got := a.ran(); got != "" {
		t.Errorf("ran %q", got)
	}
}

func TestOnlyWorkThatAFailedCheckCanSeeIsToBlame(t *testing.T) {
	a, b := twoMachines(t)
	a.withParts(parts)
	a.git("push", "-q", "origin", "main")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"api/one", "web/broken", "api/two", "readme"} {
		a.work("work-"+strings.ReplaceAll(file, "/", "-"), file, "")
		a.handOver()
	}
	a.ran()
	l := &lander{Trib: b.Trib, branch: "main"} // it remembers what failed
	step := func() {
		t.Helper()
		ref, _, err := l.sync(context.Background(), "main")
		if err != nil {
			t.Fatal(err)
		}
		if err := l.nextSettled(context.Background(), ref); err != nil {
			t.Fatal(err)
		}
	}
	step() // all of it fails
	step() // the rest lands, and the api check has seen all of that already
	files := a.remote("ls-tree", "-r", "--name-only", "main")
	if !strings.Contains(files, "api/one") || !strings.Contains(files, "api/two") || !strings.Contains(files, "readme") || strings.Contains(files, "broken") {
		t.Errorf("main has:\n%s\n%s", files, b.out)
	}
	if got := strings.Fields(a.ran()); len(got) != 2 {
		t.Errorf("ran %q", got)
	}
	step()
	a.git("fetch", "-q", "origin")
	if q := a.queued().Requests; len(q) != 1 || q[0].State != "returned" || q[0].Branch != "work-web-broken" {
		t.Errorf("left: %+v", q)
	}
	// It fails from nothing too, and the check still passes without it.
	if got := strings.Fields(a.ran()); len(got) != 2 {
		t.Errorf("then ran %q", got)
	}
}

// arriving hands over more work while the web check runs, and lets that end once some of
// it has landed.
type arriving struct {
	Backend
	hand  func()
	until func() bool
	once  *sync.Once
}

func (b arriving) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	if job.Check == "web" {
		b.once.Do(func() {
			b.hand()
			for range 600 {
				if b.until() {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
	return b.Backend.Run(ctx, job, out)
}

func TestProvenWorkOvertakesWhatIsBeingChecked(t *testing.T) {
	t.Parallel()
	for _, broken := range []bool{false, true} {
		t.Run(fmt.Sprint("broken=", broken), func(t *testing.T) {
			a, b := twoMachines(t)
			a.withParts(parts)
			a.git("push", "-q", "origin", "main")
			if err := b.run(); err != nil {
				t.Fatal(err)
			}
			hand := func(file string) {
				a.git("switch", "-q", "-c", "work-"+strings.ReplaceAll(file, "/", "-"), "main")
				a.write(file, file)
				if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", file}); err != nil {
					t.Error(err)
				}
				a.handOver()
			}
			files := func() string {
				return a.remote("ls-tree", "-r", "--name-only", "main")
			}
			// Two that need the web check to run together, and one that needs nothing.
			hand("web/one")
			hand("api/one")
			if broken {
				a.work("bad", "web/broken", "")
				a.handOver()
			} else {
				hand("web/two")
			}
			a.ran()
			b.backend = arriving{b.backend, func() {
				hand("readme")  // needs nothing either
				hand("api/two") // would need the api check to run with api/one
				a.git("fetch", "-q", "origin")
			}, func() bool { return strings.Contains(files(), "readme") && strings.Contains(files(), "api/one") }, new(sync.Once)}
			machine := newTrib(b.repo, b.backend, b.out)
			machine.overtakeEvery = 100 * time.Millisecond
			if err := tickWith(machine); err != nil {
				t.Fatal(err)
			}
			got := files()
			if !strings.Contains(got, "readme") || !strings.Contains(got, "api/one") || strings.Contains(got, "api/two") {
				t.Errorf("landed the wrong work:\n%s\n%s", got, b.out)
			}
			if both := strings.Contains(got, "web/one") && strings.Contains(got, "web/two"); both == broken {
				t.Errorf("the batch landed: %v\n%s", both, b.out)
			}
			if strings.Contains(got, "web/broken") {
				t.Error("landed broken work")
			}
			// The pass still counted after the branch moved.
			if runs := strings.Count(a.ran(), "web"); !broken && runs != 1 {
				t.Errorf("web ran %d times", runs)
			}
			l := &lander{Trib: newTrib(b.repo, b.backend, b.out), branch: "main"} // it remembers what failed
			for range 8 {
				ref, _, err := l.sync(context.Background(), "main")
				if err != nil {
					t.Fatal(err)
				}
				if err := l.nextSettled(context.Background(), ref); err != nil {
					t.Fatal(err)
				}
			}
			a.git("fetch", "-q", "origin")
			left := 0
			for _, q := range a.queued().Requests {
				if left++; q.State != "returned" || q.Branch != "bad" {
					t.Errorf("%s is %s: %s", q.Branch, q.State, q.Why)
				}
			}
			if broken != (left == 1) {
				t.Errorf("%d left", left)
			}
			if err := b.run(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestACleanCheckCatchesAMissedFile(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		// It needs lib too, but doesn't fail without it.
		a.withParts(`checks:
  web:
    run: test ! -e web/broken && test ! -e lib/broken
    files: [web]
stages: [{name: fast, checks: [web]}]
`)
		a.git("push", "-q", "origin", "main")
		b.schedule.interval = time.Millisecond
		b.quarantines, b.reverts = true, true
		stop := b.watch()
		clean := func(commit string) func() bool {
			return func() bool { c := a.see().Clean; return c != nil && c.Commit == commit }
		}
		eventually(t, "a good commit is checked from nothing", clean(a.git("rev-parse", "main")))
		stop()

		a.pushAll("lib/a", "lib/broken", "lib/c")
		bad, head := a.git("rev-parse", "main~1"), a.git("rev-parse", "main")
		stop = b.watch()
		eventually(t, "the miss is caught", func() bool { return clean(head)() && len(a.see().Short) == 1 })
		s := a.see()
		if a.sharedTag() != head {
			t.Error("the broken commit was meant to pass at first")
		}
		if len(s.Clean.Broke) != 1 || !strings.HasPrefix(s.Clean.Broke[0], "web: broken by "+short(bad)) {
			t.Errorf("blamed %v, want %s", s.Clean.Broke, short(bad))
		}

		// From here on the check gets everything, on other machines too. Work that waits
		// is no reason to go back to a commit that is broken as well.
		a.write("other", "")
		if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "other"}); err == nil {
			t.Error("it still got only what it declares")
		}
		a.git("reset", "-q", "--hard", "main")
		a.waiting("waits", "waits")
		a.git("switch", "-q", "main")
		a.pushAll("next")
		next := a.remoteMain()
		eventually(t, "the next commit fails", func() bool { return a.see().State == "failed" })
		eventually(t, "nobody is blamed for it", func() bool {
			return strings.Contains(b.said(), "nothing in this batch broke it") || strings.Contains(b.said(), "already fails at")
		})
		if a.remoteMain() != next {
			t.Errorf("main moved to %s", a.git("log", "-1", "--format=%B", a.remoteMain()))
		}

		a.git("rm", "-q", "lib/broken")
		a.git("commit", "-q", "-m", "fix")
		a.git("push", "-q", "origin", "main")
		eventually(t, "the fix is verified and trusted", func() bool { return b.verified("fast") && len(a.see().Clean.Failed) == 0 })
		stop()

		// The declaration is still short, so it isn't used, even by a new process.
		b.Trib = newTrib(b.repo, b.backend, b.out)
		a.git("fetch", "-q", "origin", "main")
		a.git("switch", "-q", "-C", "main", "origin/main")
		a.pushAll("lib/broken")
		if err := b.run(); err == nil {
			t.Error("the same mistake passed again")
		}
		a.git("rm", "-q", "lib/broken")
		a.write("trib.yaml", strings.Replace(a.git("show", "main:trib.yaml"), "[web]\nstages", "[web, lib]\nstages", 1))
		a.git("commit", "-q", "-m", "declare lib")
		a.git("push", "-q", "origin", "main")
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		if s := a.see(); len(s.Short) != 0 {
			t.Errorf("%v is still said to need more", s.Short)
		}
	}, a, b)
}

func TestOnlyJobsNeedFilteredCommits(t *testing.T) {
	f := newFixture(t)
	f.withParts(parts)
	c := plannedCheck{name: "web", Files: []string{"web"}}
	head := f.git("rev-parse", "HEAD")
	in, err := f.input(c, head)
	if err != nil || in.commit != "" || !in.only || in.tree == "" {
		t.Fatal(in, err)
	}
	job, err := f.job(t.Context(), c, head)
	if err != nil || job.Commit == "" || f.git("rev-parse", job.Commit+"^{tree}") != in.tree {
		t.Fatal(job, err)
	}
	before := gitRuns(f.repo.Dir)
	again, err := f.job(t.Context(), c, head)
	if err != nil || again.Commit != job.Commit || gitRuns(f.repo.Dir) != before {
		t.Fatal("repeated job recreated its checkout commit", err)
	}
}

func TestReuseSelectedFilesAcrossTrees(t *testing.T) {
	for pattern, reads := range map[string]int{"web": 1, "web/**": 3} {
		t.Run(pattern, func(t *testing.T) {
			f := newFixture(t)
			f.withParts(parts)
			c := plannedCheck{name: "web", Files: []string{pattern}}
			selectTree := func() (string, int) {
				t.Helper()
				head := f.git("rev-parse", "HEAD")
				if _, err := f.repo.tree(head); err != nil {
					t.Fatal(err)
				}
				before := gitRuns(f.repo.Dir)
				in, err := f.input(c, head)
				if err != nil || !in.only || in.tree == "" {
					t.Fatal(in, err)
				}
				return in.tree, gitRuns(f.repo.Dir) - before
			}
			original, _ := selectTree()
			f.write("api/b", "unrelated")
			f.git("commit", "-qm", "other part")
			if tree, runs := selectTree(); tree != original || runs != reads {
				t.Fatalf("got %s in %d commands, want %s in %d reads", tree, runs, original, reads)
			}
			f.inputs.since = time.Now().Add(-inputTTL)
			if tree, runs := selectTree(); tree != original || runs != reads+2 {
				t.Fatalf("after expiry got %s in %d commands, want %s in %d", tree, runs, original, reads+2)
			}
			f.write(".gitattributes", "web/* text")
			f.git("commit", "-qm", "metadata")
			metadata, _ := selectTree()
			if metadata == original {
				t.Fatal("ignored parent attributes")
			}
			f.write("web/a", "changed")
			f.git("commit", "-qm", "source")
			if tree, _ := selectTree(); tree == metadata {
				t.Fatal("ignored selected file change")
			}
		})
	}
}
