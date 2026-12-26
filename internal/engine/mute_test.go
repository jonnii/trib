package engine

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// muteFixture has two machines with a check whose tests are in files: one called fail-x says
// that x fails. All others that trib knows are always and shaky, and if there is a file called
// panic, a failure is all that the report has. The watcher has seen shaky fail at random.
func muteFixture(t *testing.T) (a, b *fixture) {
	t.Helper()
	first := newFixture(t)
	first.write(".gitignore", "junit.xml\n")
	first.write("trib.yaml", strings.ReplaceAll(`checks:
  good:
    run: |
      echo ran >> LOG
      { echo '<testsuite name="s">'
      for f in fail-*; do test -e $f && echo "<testcase name=\"${f#fail-}\"><failure>$f is there</failure></testcase>"; done
      test -e panic || echo '<testcase name="always"/>'
      test -e panic || test -e fail-shaky || echo '<testcase name="shaky"/>'
      echo '</testsuite>'; } > junit.xml
      ! ls fail-* 2>/dev/null
    tests: junit.xml
stages:
  - name: fast
    checks: [good]
`, "LOG", first.log))
	first.git("add", "-A")
	first.git("commit", "-q", "-m", "a check with a report")
	a, b = shareFixture(t, first)
	r := &testRecorder{repo: b.repo, branch: "main", shared: true, tell: func() {}, wake: make(chan struct{}, 1)}
	flaky := func(at time.Time, passed bool) testRun {
		run := testRun{check: "good", key: "k", at: at, tests: &Tests{Results: []TestResult{{Group: "s", Name: "always", State: TestPassed}, {Group: "s", Name: "shaky", State: TestPassed}}}, passed: passed}
		if passed {
			run.doubted, run.wasted = []TestResult{{Group: "s", Name: "shaky"}}, time.Second
		} else {
			run.tests.Results[1].State = TestFailed
		}
		return run
	}
	r.saw(flaky(time.Now().Add(-time.Hour), false))
	r.saw(flaky(time.Now().Add(-time.Hour), true))
	if err := r.share(t.Context()); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestOnlyAFlakyTestCanBeMuted(t *testing.T) {
	a, b := muteFixture(t)
	mute := MuteOptions{Test: "shaky", By: "Ann", Why: "waits for a clock"}
	if err := a.Mute(t.Context(), "main", mute); !errors.Is(err, ErrNotMuted) || !strings.Contains(err.Error(), "newer version") {
		t.Fatalf("without a watcher that knows mutes: %v", err)
	}
	stop := b.watch()
	defer stop()
	eventually(t, "the watcher says what it can do", func() bool {
		w, _ := b.repo.readWorker("main")
		return slices.Contains(w.Capabilities, muting)
	})
	if err := a.Mute(t.Context(), "main", MuteOptions{Test: "shaky"}); err == nil {
		t.Error("it needs no reason")
	}
	if err := a.Mute(t.Context(), "main", MuteOptions{Test: "always", Why: "x"}); !errors.Is(err, ErrNotMuted) {
		t.Errorf("a test that never failed: %v", err)
	}
	if err := a.Mute(t.Context(), "main", mute); err != nil {
		t.Fatal(err)
	}
	s, err := b.FreshTests(t.Context(), "main")
	if err != nil || len(s.Random) != 0 || len(s.Muted) != 1 || s.Muted[0].Mute.By != "Ann" || s.Muted[0].Mute.Why != mute.Why {
		t.Fatalf("%+v, %v", s, err)
	}

	// The failure doesn't keep work from landing, and the evidence says what failed.
	a.work("shaky", "fail-shaky", "")
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s\n%s", err, a.out, b.out)
	}
	a.git("fetch", "-q", "origin")
	message := a.git("log", "-1", "--format=%B", "origin/main")
	if e := parseTrailers(message); len(e) != 1 || !slices.Equal(e[0].muted, []string{"s:shaky"}) {
		t.Errorf("the landing says\n%s", message)
	}
	// Anything else that fails does, and so does a report that isn't complete.
	for branch, files := range map[string][]string{"bad": {"fail-login"}, "cut": {"panic"}} {
		a.git("checkout", "-q", "-b", branch, "origin/main")
		for _, file := range files {
			a.write(file, "")
		}
		a.git("commit", "-q", "-m", branch)
		if err := a.land(); !errors.Is(err, ErrReturned) {
			t.Errorf("%s: %v\n%s", branch, err, a.out)
		}
	}
	if !strings.Contains(b.out.String(), "shaky is muted, but this counts, because 1 other test of the check didn't run") {
		t.Errorf("the watcher said\n%s", b.out)
	}

	if err := a.Unmute(t.Context(), "main", MuteOptions{Test: "shaky"}); err != nil {
		t.Fatal(err)
	}
	if s, err := b.FreshTests(t.Context(), "main"); err != nil || len(s.Muted) != 0 || len(s.Random) != 1 || s.Random[0].Name != "shaky" {
		t.Errorf("after unmuting: %+v, %v", s, err)
	}
}

func TestEvidenceWithAMutedFailureCountsWhileItIsMuted(t *testing.T) {
	a, b := muteFixture(t)
	now := time.Now()
	mutes := []Mute{{Check: "good", Group: "s", Name: "shaky", By: "Ann", Time: now, Until: now.Add(muteTime)}}
	line := afterMuted(trailer("good", "k", time.Second, ""), []string{testID("s", "shaky/one two, three")})
	found := passes{}
	for _, e := range parseTrailers(line) {
		found.add(e, "with")
	}
	c := plannedCheck{name: "good", key: "k"}
	b.mutes.of("main")
	if got := b.proof(c, found); got != "" {
		t.Error("counts though nothing is muted")
	}
	publishMutes(t, a, mutes)
	if _, _, err := b.sync(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	if got := b.proof(c, found); got != "with" {
		t.Errorf("doesn't count while it is muted: %s", line)
	}
	found.add(parseTrailers(trailer("good", "k", time.Second, ""))[0], "without")
	b.mutes.mu.Lock()
	b.mutes.all[0].Until = time.Now()
	b.mutes.mu.Unlock()
	if got := b.proof(c, found); got != "without" {
		t.Errorf("proven by %q once the mute is over", got)
	}
	// Nobody can mute something for longer by hand.
	mutes[0].Until = mutes[0].Time.Add(muteTime + time.Hour)
	if left := stillMuted(mutes, time.Now()); len(left) != 0 {
		t.Errorf("still muted: %+v", left)
	}
}

func publishMutes(t *testing.T, f *fixture, all []Mute) {
	t.Helper()
	id, err := f.repo.emptyCommit(t.Context(), f.git("rev-parse", "main"), "Mute\n\n"+muteTrailer+": "+asJSON(t, all)+"\n")
	if err != nil {
		t.Fatal(err)
	}
	f.git("push", "-q", "-f", "origin", id+":refs/heads/trib/requests/@mute/main")
}

// Running a check again says nothing new if all that failed is muted.
func TestAMutedFailureIsNotTriedAgain(t *testing.T) {
	f := newFixture(t)
	command := `echo ran >> ` + f.log + `; echo '<testsuite name="s"><testcase name="shaky"><failure/></testcase></testsuite>' > junit.xml; exit 1`
	for _, muted := range [][]string{nil, {testID("s", "shaky")}} {
		f.git("commit", "-q", "--allow-empty", "-m", "next")
		job := Job{Check: "c", Command: command, Commit: f.git("rev-parse", "HEAD"), Kind: "fast", Tests: "junit.xml", Muted: muted, Sure: true}
		before := f.runs()
		res, err := f.backend.Run(t.Context(), job, f.out)
		want := 2
		if muted != nil {
			want = 1
		}
		if got := f.runs() - before; err != nil || res.Passed || got != want {
			t.Errorf("with %q muted it ran %d times, want %d: %+v, %v", muted, got, want, res, err)
		}
	}
}

// Something that breaks sometimes takes the run down while the muted test fails. If that was let
// through, main would break here.
func TestSimulatedMutes(t *testing.T) {
	t.Parallel()
	w := simulate(t, simOptions{seed: 3, clients: 2, works: 2, mutes: 2, flaky: 40, bugs: 50})
	for _, wrong := range w.wrong {
		t.Error(wrong)
	}
	for _, what := range []string{"mutes", "muted failures let through", "reports that were cut off"} {
		if w.seen[what] == 0 {
			t.Errorf("no %s in %v", what, w.seen)
		}
	}
	if t.Failed() {
		t.Log(strings.Join(w.log, "\n"))
	}
}

// CheckMutesThroughThePage has somebody mute a test on the page, for a week more, and unmute it.
func CheckMutesThroughThePage(t *testing.T, handler func(context.Context, *Trib, string, string) http.Handler) {
	a, b := muteFixture(t)
	a.git("fetch", "-q", "origin", "+refs/trib/*:refs/trib/*")
	const password = "a long enough password"
	page := httptest.NewServer(handler(context.Background(), a.Trib, "main", password))
	defer page.Close()
	ask := func(method, path, body string, headers ...string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, page.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("ann", password)
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		said, _ := io.ReadAll(res.Body)
		return res.StatusCode, strings.TrimSpace(string(said))
	}
	const shaky, mute = `{"check": "good", "group": "s", "name": "shaky", "off": true}`, `{"check": "good", "group": "s", "name": "shaky", "why": "waits for\na clock"}`
	if code, why := ask("POST", "/mute", mute); code != http.StatusConflict {
		t.Errorf("took what nobody would hear of: %d %s", code, why)
	}
	if err := b.WatchPage(page.URL, password); err != nil {
		t.Fatal(err)
	}
	stop := b.watch()
	defer stop()
	eventually(t, "the page can mute", func() bool {
		_, status := ask("GET", "/status.json", "")
		w, _ := b.repo.readWorker("main")
		return strings.Contains(status, `"mutes":true`) && slices.Contains(w.Capabilities, muting)
	})
	if code, _ := ask("POST", "/mute", mute, "Sec-Fetch-Site", "cross-site"); code != http.StatusForbidden {
		t.Errorf("another site could mute: %d", code)
	}
	for body, want := range map[string]int{
		`{"check": "good", "group": "s", "name": "shaky", "why": " "}`: http.StatusBadRequest,
		strings.Replace(mute, "shaky", "always", 1):                    http.StatusConflict,
		shaky:  http.StatusConflict, // it isn't muted yet
		"junk": http.StatusBadRequest,
	} {
		if code, why := ask("POST", "/mute", body); code != want {
			t.Errorf("%s: %d %s", body, code, why)
		}
	}
	if code, why := ask("POST", "/mute", mute); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, why)
	}
	eventually(t, "it is muted", func() bool {
		_, tests := ask("GET", "/tests.json", "")
		_, status := ask("GET", "/status.json", "")
		return strings.Contains(tests, `"by":"ann on the page","why":"waits for a clock"`) && !strings.Contains(status, `"muting"`)
	})
	if code, why := ask("POST", "/mute", shaky); code != http.StatusAccepted {
		t.Fatalf("%d %s", code, why)
	}
	eventually(t, "it counts again", func() bool {
		_, tests := ask("GET", "/tests.json", "")
		return strings.Contains(tests, `"muted":[]`)
	})
}

func TestWhatWasAskedIsDoneOnce(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration) []Mute { return []Mute{{Check: "c", Name: "n", Time: now.Add(d)}} }
	for _, c := range []struct {
		off  bool
		all  []Mute
		want bool
	}{
		{false, nil, false}, {false, at(-time.Hour), false}, {false, at(0), true}, {false, at(time.Minute), true},
		{true, nil, true}, {true, at(-time.Hour), false}, {true, at(0), false}, {true, at(time.Minute), true},
	} {
		if got := (MuteAsk{Check: "c", Name: "n", Off: c.off, Time: now}).Settled(c.all); got != c.want {
			t.Errorf("off %t with %+v: %t", c.off, c.all, got)
		}
	}
}
