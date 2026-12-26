package engine

import (
	"strings"
	"testing"
	"time"
)

func TestTries(t *testing.T) {
	report := func(results ...string) *Tests {
		all := &Tests{}
		for _, r := range results {
			name, broken := strings.CutPrefix(r, "!")
			state := TestPassed
			if broken {
				state = TestFailed
			}
			all.Results = append(all.Results, TestResult{Name: name, State: state})
		}
		return all
	}
	for _, c := range []struct {
		about string
		runs  []*Tests // nil has no report; they all fail unless every test in them passes
		want  bool
	}{
		{"the same test each time", []*Tests{report("!a", "b"), report("!a", "b")}, false},
		{"another test each time", []*Tests{report("!a", "b"), report("a", "!b")}, true},
		{"one test each time and another once", []*Tests{report("!a", "!b"), report("!a", "b")}, false},
		{"a test that didn't get its turn again", []*Tests{report("!a", "b"), report("!b")}, false},
		{"no report", []*Tests{nil, nil}, false},
		{"no report once", []*Tests{report("!a", "b"), report("a", "!b"), nil}, false},
		{"a pass", []*Tests{nil, report("a")}, true},
		{"only passes", []*Tests{report("a"), report("a")}, false},
	} {
		var n tries
		for _, r := range c.runs {
			n.add(r != nil && len(r.failed()) == 0, r)
		}
		if got := n.random(); got != c.want {
			t.Errorf("%s: random is %t", c.about, got)
		}
	}
}

// randomly has a check on two machines that fails in the runs of the watcher that a shell
// condition names, going by how many there were. It watches until the newest commit was checked from
// nothing.
func randomly(t *testing.T, passes string, verify int) (a *fixture, c *CleanCheck, said string) {
	a, b := twoMachines(t)
	a.check("echo ran >>LOG; n=$(wc -l <LOG); " + passes)
	a.git("push", "-q", "origin", "main")
	for range verify {
		b.run()
	}
	a.git("fetch", "-q", "--tags", "origin")
	if a.sharedTag() != a.git("rev-parse", "main") {
		t.Fatalf("it wasn't verified:\n%s", b.out)
	}
	b.schedule.interval = time.Hour
	stop := b.watch()
	eventually(t, "it is checked from nothing", func() bool { c = a.see().Clean; return c != nil })
	stop()
	return a, c, b.out.String()
}

func TestACleanCheckRepeatsBeforeItBlames(t *testing.T) {
	a, c, out := randomly(t, "test $n = 1 || test $n -gt 3", 1)
	if len(c.Failed) > 0 || len(c.Random) != 1 || a.runs() != 4 || c.Passed != c.Commit {
		t.Errorf("%d runs, %+v\n%s", a.runs(), c, out)
	}
	if !strings.Contains(out, "good fails at random: it failed 2 of 3 times from nothing") {
		t.Errorf("said\n%s", out)
	}
	if len(a.reported().Disproved) > 0 || len(a.see().Flaky) != 1 {
		t.Errorf("reported %+v", a.reported())
	}
}

// reported is what the watcher's report says, as others fetch it.
func (f *fixture) reported() Report {
	f.t.Helper()
	f.see()
	rep, err := f.repo.report("fast")
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

// What was seen on the same files counts, however often the check fails now.
func TestACleanCheckRemembersWhatFailsAtRandom(t *testing.T) {
	a, c, out := randomly(t, "test $n = 2", 2)
	if len(c.Failed) > 0 || a.runs() != 4 || len(a.reported().Disproved) > 0 {
		t.Errorf("%d runs, %+v\n%s", a.runs(), c, out)
	}
	if c.Passed != "" {
		t.Error("it says that the commit passed from nothing")
	}
	if len(c.Random) != 1 || !strings.Contains(c.Random[0], "it failed all 2 times from nothing, but passed on the same files before") {
		t.Errorf("said %q", c.Random)
	}
}

func TestACleanCheckStillFindsWhatFailsEachTime(t *testing.T) {
	a, c, out := randomly(t, "test $n = 1", 1)
	if len(c.Failed) != 1 || len(c.Random) > 0 || a.runs() != 5 || len(a.reported().Disproved) != 1 {
		t.Errorf("%d runs, %+v\n%s", a.runs(), c, out)
	}
}
