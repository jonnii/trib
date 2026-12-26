package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

var bookStart = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// ran is a run of a check in which some tests passed and others didn't. A name can start with
// - for one that failed and ~ for one that was skipped.
func ran(at time.Time, key string, names ...string) testRun {
	run := testRun{check: "test", key: EvidenceKey(key), at: at, on: "linux/amd64", tests: &Tests{}, passed: true}
	for _, name := range names {
		r := TestResult{Group: "g", Name: strings.TrimLeft(name, "-~"), State: TestPassed, Seconds: 1}
		switch name[0] {
		case '-':
			r.State, r.Said, run.passed = TestFailed, "wrong", false
		case '~':
			r.State, r.Said = TestSkipped, "no browser"
		}
		run.tests.Results = append(run.tests.Results, r)
	}
	return run
}

func newsNames(all []TestNews) (names []string) {
	for _, n := range all {
		names = append(names, n.Name)
	}
	return names
}

func TestOnlyWhatPassesOnTheSameFilesIsFlaky(t *testing.T) {
	var b TestBook
	b.add(ran(bookStart, "1", "a", "-b", "-c", "~d"))
	again := ran(bookStart.Add(time.Minute), "1", "a", "b", "~d") // c isn't in it
	again.doubted, again.wasted = b.Checks[0].results("b", "c"), time.Minute
	b.add(again)
	b.add(again) // the same files can pass more than once
	b.add(ran(bookStart.Add(2*time.Minute), "2", "-a"))
	b.add(ran(bookStart.Add(3*time.Minute), "3", "a", "b", "~d"))

	s := b.summary(bookStart.Add(time.Hour), nil)
	if got := newsNames(s.Random); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("flaky are %q", got)
	}
	if n := s.Random[0]; n.Runs != 5 || n.Failed != 1 || n.Flaky != 1 || n.Wasted != 30 || n.Last.Said != "wrong" || len(n.Past) != 4 || !n.Past[0].Failed {
		t.Errorf("b: %+v", n)
	}
	if s.Known != 3 || s.Runs != 5 || s.Flaky != 1 || s.Wasted != 60 {
		t.Errorf("in all: %+v", s.TestTotals)
	}
	if len(s.Skipped) != 1 || s.Skipped[0].Name != "d" || s.Skipped[0].Why != "no browser" {
		t.Errorf("skipped: %+v", s.Skipped)
	}
	if s := b.summary(bookStart.Add(bookTime+time.Hour), nil); len(s.Random) != 0 || s.Known != 0 || s.Runs != 0 {
		t.Errorf("two weeks later: %+v", s)
	}
}

func (c CheckTests) results(names ...string) (all []TestResult) {
	for _, name := range names {
		all = append(all, TestResult{Group: "g", Name: name})
	}
	return all
}

// A busy machine makes all tests slower, which says nothing about any of them.
func TestATestIsOnlySlowerIfTheOthersAreNot(t *testing.T) {
	for _, c := range []struct {
		a, b float64
		want []string
	}{{4, 1, []string{"a"}}, {4, 4, nil}, {1.2, 1, nil}, {1, 1, nil}} {
		var b TestBook
		for i := range 50 {
			run := ran(bookStart.Add(time.Duration(i)*time.Hour), "k", "a", "b", "c", "d", "e")
			if i >= 40 {
				for j := range run.tests.Results {
					run.tests.Results[j].Seconds = c.b
				}
				run.tests.Results[0].Seconds = c.a
			}
			b.add(run)
		}
		if got := newsNames(b.summary(bookStart.Add(50*time.Hour), nil).Slower); !slices.Equal(got, c.want) {
			t.Errorf("a at %v and the rest at %v: slower are %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

func TestATestThatIsGoneIsForgotten(t *testing.T) {
	var b TestBook
	b.add(ran(bookStart, "1", "a", "b"))
	b.add(ran(bookStart.Add(time.Hour), "2", "-a")) // a panic can end it early
	if s := b.summary(bookStart.Add(time.Hour), nil); s.Known != 2 {
		t.Errorf("a run that failed took away a test: %+v", s)
	}
	b.add(ran(bookStart.Add(2*time.Hour), "3", "a"))
	if s := b.summary(bookStart.Add(2*time.Hour), nil); s.Known != 1 {
		t.Errorf("knows %d tests", s.Known)
	}
}

// Two watchers run side by side for a moment when one replaces the other.
func TestWatchersAddToTheSameTestBook(t *testing.T) {
	a, b := twoMachines(t)
	recorder := func(f *fixture) *testRecorder {
		return &testRecorder{repo: f.repo, branch: "main", shared: true, tell: func() {}, wake: make(chan struct{}, 1)}
	}
	first, second := recorder(a), recorder(b)
	now := time.Now()
	one := ran(now, "1", "x")
	first.saw(one)
	first.saw(one) // for other work that waited for the same run
	second.saw(ran(now, "2", "y"))
	for _, r := range []*testRecorder{first, second} {
		if err := r.share(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, some := r.wait(); some {
			t.Error("still has something to share")
		}
	}
	s, err := a.FreshTests(t.Context(), "main")
	if err != nil || s.Runs != 2 {
		t.Errorf("%+v, %v", s, err)
	}
}

func TestTheWatcherFindsAFlakyTest(t *testing.T) {
	first := newFixture(t)
	first.reporting()
	// It fails once if the work has a file for that.
	const shaky = `test ! -e once || test -e LOG.once || {
        touch LOG.once
        echo '<testsuite name="s"><testcase name="always"/><testcase name="shaky"><failure>timed out</failure></testcase></testsuite>' > junit.xml
        exit 1
      }
      echo '<testsuite name="s"><testcase name="always"/><testcase name="shaky"/></testsuite>' > junit.xml
      ! ls fail-*`
	first.write("trib.yaml", strings.ReplaceAll(strings.Replace(reports, "! ls fail-*", shaky, 1), "LOG", first.log))
	first.git("commit", "-q", "-am", "one that can be shaky")
	a, b := shareFixture(t, first)
	stop := b.watch()
	a.work("shaky", "once", "")
	err := a.land()
	stop()
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, a.out, b.out)
	}
	s, err := a.FreshTests(t.Context(), "main")
	if err != nil || !slices.Equal(newsNames(s.Random), []string{"shaky"}) {
		t.Fatalf("%+v, %v\n%s", s, err, b.out)
	}
	if last := s.Random[0].Last; last.Branch != "shaky" || last.Said != "timed out" || last.Title == "" || last.On == "" {
		t.Errorf("last %+v", last)
	}
	var book TestBook
	if err := a.repo.readReport(protocol.TestsOf("main"), &book); err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(book); len(data) > 2000 {
		t.Errorf("two tests take %d bytes: %s", len(data), data)
	}
}
