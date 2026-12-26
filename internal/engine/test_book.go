package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// The test book of a branch has what trib watch saw of each test. It is a report of its own,
// because it is much longer than the others and changes less often.

const (
	// bookTime is how far back the figures go.
	bookTime = 14 * 24 * time.Hour
	// mostTests is how many tests a book has. Those that come after that aren't in it.
	mostTests = 20000
	// mostFailures and mostRuns are how much a book has of a test that failed.
	mostFailures, mostRuns = 30, 60
	// bookSettles is how long something new waits for more before the book is shared, and
	// bookWaits the same if no test failed. bookFull is how many runs can wait for that.
	bookSettles, bookWaits = time.Minute, 20 * time.Minute
	bookFull               = 24
)

// TestBook is what is known about the tests of a branch.
type TestBook struct {
	Updated time.Time    `json:"updated"`
	Checks  []CheckTests `json:"checks"`
}

// CheckTests are the tests of a check.
type CheckTests struct {
	Name  string       `json:"name"`
	Last  time.Time    `json:"last"` // when it last ran
	Days  []TestDay    `json:"days"` // oldest first
	Tests []TestRecord `json:"tests"`
}

// TestDay is what the runs of a check came to on one day, in UTC.
type TestDay struct {
	Day    string  `json:"day"`
	Runs   int     `json:"runs"`
	Flaky  int     `json:"flaky,omitempty"`  // that failed, though the same files passed
	Wasted float64 `json:"wasted,omitempty"` // the seconds that those took
}

// TestRecord is what is known about a test.
type TestRecord struct {
	Group string    `json:"group,omitempty"`
	Name  string    `json:"name"`
	First string    `json:"first"`           // the day that it was first seen
	State TestState `json:"state,omitempty"` // how it last went, or empty if it passed
	Why   string    `json:"why,omitempty"`   // it was skipped
	Ran   bool      `json:"ran,omitempty"`   // whether it was ever more than skipped
	// Gone is since when it isn't in the reports of runs that pass.
	Gone *time.Time `json:"gone,omitempty"`
	// Lately and Usually are how long it takes: over about the last 5 times it passed, and
	// over about the last 50.
	Lately  float64 `json:"lately,omitempty"`
	Usually float64 `json:"usually,omitempty"`
	Passes  int     `json:"passes,omitempty"`
	// Failures has the newest first. Runs has the last ones since it first failed, oldest first.
	Failures []TestFailure `json:"failures,omitempty"`
	Runs     []TestRun     `json:"runs,omitempty"`
}

// TestFailure is one time that a test failed.
type TestFailure struct {
	Time   time.Time   `json:"time"`
	Key    EvidenceKey `json:"key"`
	On     string      `json:"on,omitempty"`     // the platform
	Commit string      `json:"commit,omitempty"` // what was checked, or the work that was landing
	Branch string      `json:"branch,omitempty"` // that work's
	Title  string      `json:"title,omitempty"`
	Said   string      `json:"said,omitempty"` // only of the newest one
	// Let says that the check passed all the same, because the test was muted.
	Let bool `json:"let,omitempty"`
	// Flaky says that it then passed on the same files, and Wasted how long the runs took
	// that failed because of it.
	Flaky  bool    `json:"flaky,omitempty"`
	Wasted float64 `json:"wasted,omitempty"`
}

// TestRun is one run of a test.
type TestRun struct {
	Time    time.Time `json:"time"`
	Seconds float64   `json:"seconds"`
	Failed  bool      `json:"failed,omitempty"`
}

// testRun is a run of a check, as far as it says something about its tests.
type testRun struct {
	check  string
	key    EvidenceKey
	at     time.Time
	on     Platform
	about  Flake // which work it was for
	title  string
	tests  *Tests
	passed bool
	// doubted are tests that had failed on the same files, in runs that took wasted.
	doubted []TestResult
	wasted  time.Duration
	muted   []string // the IDs of those that failed without failing the check
}

func (run testRun) urgent() bool { return !run.passed || len(run.doubted)+len(run.muted) > 0 }

const dayFormat = "2006-01-02"

func milli(s float64) float64 { return math.Round(s*1000) / 1000 }

// add takes in a run.
func (b *TestBook) add(run testRun) {
	b.Updated = run.at
	i := slices.IndexFunc(b.Checks, func(c CheckTests) bool { return c.Name == run.check })
	if i < 0 {
		i = len(b.Checks)
		b.Checks = append(b.Checks, CheckTests{Name: run.check})
	}
	all := 0
	for _, c := range b.Checks {
		all += len(c.Tests)
	}
	b.Checks[i].add(run, mostTests-all)
	b.forget(run.at)
}

func (c *CheckTests) day(at time.Time) *TestDay {
	name := at.UTC().Format(dayFormat)
	i := slices.IndexFunc(c.Days, func(d TestDay) bool { return d.Day == name })
	if i < 0 {
		i = len(c.Days)
		c.Days = append(c.Days, TestDay{Day: name})
	}
	return &c.Days[i]
}

func (c *CheckTests) add(run testRun, room int) {
	c.Last = run.at
	day := c.day(run.at)
	day.Runs++
	known := make(map[[2]string]int, len(c.Tests))
	for i, t := range c.Tests {
		known[[2]string{t.Group, t.Name}] = i
	}
	failed := map[[2]string]bool{}
	for _, r := range run.tests.failed() {
		failed[[2]string{r.Group, r.Name}] = true
	}
	doubted := map[[2]string]bool{}
	for _, r := range run.doubted {
		doubted[[2]string{r.Group, r.Name}] = true
	}
	there, unsteady := make([]bool, len(c.Tests), len(c.Tests)+len(run.tests.Results)), false
	for _, r := range run.tests.Results {
		id := [2]string{r.Group, r.Name}
		i, ok := known[id]
		if !ok {
			if room <= 0 {
				continue
			}
			room--
			i = len(c.Tests)
			known[id], there = i, append(there, true)
			c.Tests = append(c.Tests, TestRecord{Group: r.Group, Name: r.Name, First: day.Day})
		}
		there[i] = true
		t := &c.Tests[i]
		t.took(r, run, failed[id])
		if doubted[id] && r.State == TestPassed && t.flaked(run, len(run.doubted)) {
			unsteady = true
		}
	}
	if unsteady {
		day.Flaky++
		day.Wasted = milli(day.Wasted + run.wasted.Seconds())
	}
	if !run.passed {
		return // it may have ended before it got to all of them
	}
	for i := range c.Tests {
		if t := &c.Tests[i]; there[i] {
			t.Gone = nil
		} else if t.Gone == nil {
			t.Gone = &run.at
		}
	}
}

// took takes in one result. A test of which only a part failed isn't itself a failure.
func (t *TestRecord) took(r TestResult, run testRun, failed bool) {
	t.State, t.Why = r.State, ""
	switch r.State {
	case TestSkipped:
		t.Why = r.Said
		return
	case TestPassed:
		t.State = ""
		t.Passes++
		blend := func(old *float64, over int) { *old = milli(*old + (r.Seconds-*old)/float64(min(t.Passes, over))) }
		blend(&t.Lately, 5)
		blend(&t.Usually, 50)
	case TestFailed:
	}
	t.Ran = true
	if failed {
		for i := range t.Failures {
			t.Failures[i].Said = ""
		}
		f := TestFailure{Time: run.at, Key: run.key, On: string(run.on), Commit: run.about.Commit, Branch: run.about.Branch, Title: run.title, Said: r.Said, Let: len(run.muted) > 0}
		t.Failures = append([]TestFailure{f}, t.Failures...)
		t.Failures = t.Failures[:min(len(t.Failures), mostFailures)]
	}
	if len(t.Failures) > 0 {
		t.Runs = append(t.Runs, TestRun{Time: run.at, Seconds: milli(r.Seconds), Failed: failed})
		t.Runs = t.Runs[max(0, len(t.Runs)-mostRuns):]
	}
}

// flaked notes that a test passed on the files that it had failed on, and says whether that is
// new. What was wasted is shared among all those that failed.
func (t *TestRecord) flaked(run testRun, among int) (found bool) {
	for i := range t.Failures {
		f := &t.Failures[i]
		if f.Key != run.key || f.Flaky {
			continue
		}
		f.Flaky = true
		if !found {
			f.Wasted = milli(run.wasted.Seconds() / float64(among))
		}
		found = true
	}
	return found
}

// forget leaves out what is too old.
func (b *TestBook) forget(now time.Time) {
	since := now.Add(-bookTime)
	b.Checks = slices.DeleteFunc(b.Checks, func(c CheckTests) bool { return c.Last.Before(since) })
	for i := range b.Checks {
		c := &b.Checks[i]
		c.Days = slices.DeleteFunc(c.Days, func(d TestDay) bool { return d.Day <= since.UTC().Format(dayFormat) })
		c.Tests = slices.DeleteFunc(c.Tests, func(t TestRecord) bool { return t.Gone != nil && t.Gone.Before(since) })
		for j := range c.Tests {
			t := &c.Tests[j]
			t.Failures = slices.DeleteFunc(t.Failures, func(f TestFailure) bool { return f.Time.Before(since) })
			if len(t.Failures) == 0 {
				t.Failures, t.Runs = nil, nil
			}
		}
	}
}

// testRecorder shares what the watcher sees of tests. A nil one does nothing.
type testRecorder struct {
	repo   Repo
	branch string
	shared bool
	tell   func() // that the book changed

	mu      sync.Mutex
	pending []testRun
	wake    chan struct{}
}

// saw takes in a run. Work that waits for the same run of a check gets the same reports, which
// only count once.
func (r *testRecorder) saw(run testRun) {
	if r == nil || run.tests == nil || len(run.tests.Results) == 0 {
		return
	}
	r.mu.Lock()
	if !slices.ContainsFunc(r.pending, func(o testRun) bool { return o.tests == run.tests }) {
		r.pending = append(r.pending, run)
	}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// wait says how long what is pending can still wait, and whether there is any.
func (r *testRecorder) wait() (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) == 0 {
		return 0, false
	}
	if len(r.pending) >= bookFull {
		return 0, true
	}
	until := r.pending[0].at.Add(bookWaits)
	for _, run := range r.pending {
		if soon := run.at.Add(bookSettles); run.urgent() && soon.Before(until) {
			until = soon
		}
	}
	return max(0, time.Until(until)), true
}

// share adds what is pending to the book that everybody has. Another watcher may have changed
// that, such as the one that this replaces, so it starts from what is there each time.
func (r *testRecorder) share(ctx context.Context) error {
	r.mu.Lock()
	runs := slices.Clone(r.pending)
	r.mu.Unlock()
	if len(runs) == 0 {
		return nil
	}
	ref := protocol.TestsOf(r.branch)
	for try := 1; ; try++ {
		old, err := r.repo.ref(ref)
		if err != nil {
			return err
		}
		var book TestBook
		if err := r.repo.readReport(ref, &book); err != nil {
			book = TestBook{} // nobody can read it, so nothing is lost
		}
		for _, run := range runs {
			book.add(run)
		}
		data, err := json.Marshal(book)
		if err != nil {
			return err
		}
		id, err := r.repo.addReport(ctx, string(data))
		if err != nil {
			return err
		}
		if r.shared {
			err = r.repo.commands().Push(ctx, remoteName, git.Transaction{{Ref: git.Ref(ref), Old: old, New: id}})
			if err != nil && try < 3 && strings.Contains(err.Error(), "stale info") {
				if err := r.repo.fetchRefs(ctx, mirrorFetchArgs([]string{"+" + protocol.Tests + "*:" + protocol.Tests + "*"})); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
		}
		unlock := r.repo.lockRefs()
		_, err = r.repo.git("update-ref", ref, id)
		unlock()
		if err != nil {
			return err
		}
		r.mu.Lock()
		r.pending = r.pending[len(runs):]
		r.mu.Unlock()
		r.tell()
		return nil
	}
}

// startTestBook keeps the test book of a branch until the returned function is called.
func (t *Trib) startTestBook(ctx context.Context, branch string, shared bool) (stop func()) {
	r := &testRecorder{repo: t.repo, branch: branch, shared: shared, tell: t.page.tell, wake: make(chan struct{}, 1)}
	t.tests = r
	quit, done := make(chan struct{}), make(chan struct{})
	complained := false
	share := func(ctx context.Context) error {
		err := r.share(ctx)
		if err != nil && ctx.Err() == nil && !complained {
			fmt.Fprintf(t.out, "couldn't share what is known about tests: %v\n", err)
		}
		complained = err != nil
		return err
	}
	go func() {
		defer close(done)
		again := time.Duration(0) // after it failed
		for {
			var due <-chan time.Time
			if wait, some := r.wait(); some {
				due = time.After(max(wait, again))
			}
			select {
			case <-r.wake:
			case <-due:
				again = 0
				if share(ctx) != nil {
					again = bookSettles
				}
			case <-quit:
				return
			}
		}
	}()
	return func() {
		close(quit)
		<-done
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		share(last)
	}
}

// saw records what a run of a check says about its tests, and which had failed before.
func (t *Trib) saw(c plannedCheck, commit string, res Result, before failures) {
	if t.tests == nil || c.outside {
		return
	}
	// What failed before it ran again from nothing was a run too.
	if res.Before != nil && res.Passed {
		t.tests.saw(t.testRun(c, commit, res.on, res.Before, false, nil))
	}
	if res.Tests == nil {
		return
	}
	run := t.testRun(c, commit, res.on, res.Tests, res.Passed, res.Muted)
	if res.Passed {
		run.doubted, run.wasted = before.failed, before.took
	}
	t.tests.saw(run)
}

func (t *Trib) testRun(c plannedCheck, commit string, on Platform, tests *Tests, passed bool, muted []string) testRun {
	run := testRun{check: c.name, key: c.key, at: time.Now(), on: on, tests: tests, passed: passed, muted: muted}
	if run.urgent() {
		run.about = t.flake(c, commit, failures{})
		run.title = t.repo.titleOf(run.about.Commit)
	}
	return run
}

// titleOf is the first line of a commit's message, or empty if there is none.
func (r Repo) titleOf(commit string) string {
	title, _ := r.git("show", "--no-patch", "--format=%s", "--end-of-options", commit, "--")
	return oneLine(title, 200)
}

// TestSummary is what people want to know about the tests of a branch.
type TestSummary struct {
	Updated *time.Time `json:"updated,omitempty"` // nil if no check says how its tests went
	TestTotals
	Checks []CheckTotals `json:"checks"`
	// Muted has the tests whose failures don't count now, and Random those that failed at random
	// and aren't muted, by what it cost.
	Muted   []TestNews `json:"muted"`
	Random  []TestNews `json:"random"`
	Slower  []TestNews `json:"slower"`
	Skipped []TestNews `json:"skipped"` // that never ran
}

// TestTotals are figures of the last 14 days.
type TestTotals struct {
	Known  int     `json:"known"`  // tests
	Runs   int     `json:"runs"`   // of checks
	Flaky  int     `json:"flaky"`  // how many of these failed, though the same files passed
	Wasted float64 `json:"wasted"` // the seconds that those took
}

func (t *TestTotals) add(o TestTotals) {
	t.Known, t.Runs, t.Flaky, t.Wasted = t.Known+o.Known, t.Runs+o.Runs, t.Flaky+o.Flaky, milli(t.Wasted+o.Wasted)
}

// CheckTotals are those of a check.
type CheckTotals struct {
	Name string `json:"name"`
	TestTotals
	Muted int `json:"muted,omitempty"`
}

// TestNews is a test that there is something to say about.
type TestNews struct {
	Check  string `json:"check"`
	Group  string `json:"group,omitempty"`
	Name   string `json:"name"`
	Runs   int    `json:"runs"`   // of its check since it was first seen, in the last 14 days
	Failed int    `json:"failed"` // in that time, for whatever reason
	Flaky  int    `json:"flaky"`  // and how many of them passed on the same files
	// Wasted is the seconds that its part of those runs took.
	Wasted  float64      `json:"wasted,omitempty"`
	Lately  float64      `json:"lately,omitempty"`
	Usually float64      `json:"usually,omitempty"`
	Why     string       `json:"why,omitempty"`
	Last    *TestFailure `json:"last,omitempty"` // the last time that it was flaky, or muted
	Mute    *Mute        `json:"mute,omitempty"`
	Let     int          `json:"let,omitempty"` // how many failures didn't count since it was muted
	Past    []TestRun    `json:"past,omitempty"`
}

const (
	// A test is slower if it takes this much more than usual, both in parts and in seconds.
	// A busy machine makes all of them slower, so that is taken out first.
	testSlowerBy, testSlowerFor = 1.5, 1.0
	// slowerAfter is how often it has to have passed before anything is usual.
	slowerAfter = 20
	// mostSlower is how many of them are worth a look.
	mostSlower = 10
)

// summary says what stands out.
func (b *TestBook) summary(now time.Time, muted []Mute) TestSummary {
	b.forget(now)
	s := TestSummary{Checks: []CheckTotals{}, Muted: []TestNews{}, Random: []TestNews{}, Slower: []TestNews{}, Skipped: []TestNews{}}
	if !b.Updated.IsZero() {
		s.Updated = &b.Updated
	}
	for _, c := range b.Checks {
		totals := CheckTotals{Name: c.Name}
		for _, m := range muted {
			if m.Check == c.Name {
				totals.Muted++
			}
		}
		for _, d := range c.Days {
			totals.add(TestTotals{0, d.Runs, d.Flaky, d.Wasted})
		}
		var lately, usually float64
		for _, t := range c.Tests {
			if t.Gone == nil && t.Passes >= slowerAfter {
				lately, usually = lately+t.Lately, usually+t.Usually
			}
		}
		busy := 1.0
		if usually > 0 {
			busy = max(1, lately/usually)
		}
		for _, t := range c.Tests {
			if t.Gone != nil {
				continue // it may come back, and work that lands still knows it
			}
			totals.Known++
			n := t.news(c)
			if i := slices.IndexFunc(muted, func(m Mute) bool { return m.covers(c.Name, t.Group, t.Name) }); i >= 0 && (n.Failed > 0 || muted[i].Name == t.Name) {
				n.Mute = &muted[i]
				for _, f := range t.Failures {
					if f.Let && !f.Time.Before(n.Mute.Time) {
						n.Let++
					}
				}
				s.Muted = append(s.Muted, n)
			} else if n.Flaky > 0 {
				s.Random = append(s.Random, n)
			}
			if usual := t.Usually * busy; t.Passes >= slowerAfter && t.Lately > usual*testSlowerBy && t.Lately-usual > testSlowerFor {
				s.Slower = append(s.Slower, n)
			}
			if t.State == TestSkipped && !t.Ran {
				s.Skipped = append(s.Skipped, n)
			}
		}
		s.Checks = append(s.Checks, totals)
		s.add(totals.TestTotals)
	}
	slices.SortFunc(s.Checks, func(a, b CheckTotals) int { return cmp.Compare(a.Name, b.Name) })
	byName := func(a, b TestNews) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Check, b.Check)) }
	slices.SortFunc(s.Random, func(a, b TestNews) int { return cmp.Or(cmp.Compare(b.Wasted, a.Wasted), byName(a, b)) })
	slices.SortFunc(s.Slower, func(a, b TestNews) int {
		return cmp.Or(cmp.Compare(b.Lately-b.Usually, a.Lately-a.Usually), byName(a, b))
	})
	for i, m := range muted {
		if !slices.ContainsFunc(s.Muted, func(n TestNews) bool { return n.Mute == &muted[i] }) {
			s.Muted = append(s.Muted, TestNews{Check: m.Check, Group: m.Group, Name: m.Name, Mute: &muted[i]}) // it is gone
		}
	}
	slices.SortFunc(s.Muted, func(a, b TestNews) int { return cmp.Or(a.Mute.Until.Compare(b.Mute.Until), byName(a, b)) })
	slices.SortFunc(s.Skipped, byName)
	s.Slower = s.Slower[:min(len(s.Slower), mostSlower)]
	return s
}

func (t TestRecord) news(c CheckTests) TestNews {
	n := TestNews{Check: c.Name, Group: t.Group, Name: t.Name, Failed: len(t.Failures), Lately: t.Lately, Usually: t.Usually, Why: t.Why, Past: t.Runs}
	for _, d := range c.Days {
		if d.Day >= t.First {
			n.Runs += d.Runs
		}
	}
	for i, f := range t.Failures {
		if !f.Flaky && !f.Let {
			continue
		}
		if f.Flaky {
			n.Flaky++
		}
		if n.Last == nil {
			n.Last = &t.Failures[i]
			n.Last.Said = cmp.Or(f.Said, t.Failures[0].Said)
		}
		n.Wasted = milli(n.Wasted + f.Wasted)
	}
	return n
}

// Mutes returns the tests whose failures don't count on a branch now, as of the last sync.
func (t *Reader) Mutes(branch string) []Mute {
	t.mutes.of(branch)
	return t.mutes.now(t.repo)
}

// Tests says what is known about the tests of a branch, as of the last sync.
func (t *Reader) Tests(branch string) (TestSummary, error) {
	var book TestBook
	err := t.repo.readReport(protocol.TestsOf(branch), &book)
	t.mutes.of(branch)
	return book.summary(time.Now(), t.mutes.now(t.repo)), err
}

// FreshTests is Tests after a sync.
func (t *Reader) FreshTests(ctx context.Context, branch string) (TestSummary, error) {
	if _, _, err := t.sync(ctx, branch); err != nil {
		return TestSummary{}, err
	}
	return t.Tests(branch)
}
