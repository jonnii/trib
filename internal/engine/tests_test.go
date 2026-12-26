package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The reports are what the tools wrote for a few tests each.
func TestReportsOfRealTools(t *testing.T) {
	for _, c := range []struct {
		file           string
		tests          int
		failed, groups []string
		skipped        []string
	}{
		{"go", 4, []string{"TestTable/two"}, []string{"cases/sub"}, nil},
		{"go-panic", 1, []string{"TestFlaky"}, []string{"cases/panics"}, nil},
		{"go-hang", 2, []string{"TestMain", "TestFlaky"}, []string{"cases/hang", "cases/hang"}, nil},
		{"pytest", 1, []string{"test_b"}, []string{"pytest"}, nil},
		{"node", 3, []string{"bad"}, []string{"box"}, []string{"later: needs a browser"}},
		{"vitest", 3, []string{"box > bad"}, []string{"a.test.js"}, []string{"box > later: "}},
		{"jest", 3, []string{"box bad"}, []string{"box"}, []string{"box later: "}},
	} {
		got := readReports("testdata/reports", c.file+".xml")
		var failed, groups, skipped []string
		for _, r := range got.failed() {
			failed, groups = append(failed, r.Name), append(groups, r.Group)
			if r.Said == "" {
				t.Errorf("%s: nothing about why %s failed", c.file, r.Name)
			}
		}
		for _, r := range got.Results {
			if r.State == TestSkipped {
				skipped = append(skipped, r.Name+": "+r.Said)
			}
		}
		if got.Trouble != "" || len(got.Results) != c.tests || !slices.Equal(failed, c.failed) || !slices.Equal(groups, c.groups) || !slices.Equal(skipped, c.skipped) {
			t.Errorf("%s: %d tests, failed %q in %q, skipped %q, trouble %q", c.file, len(got.Results), failed, groups, skipped, got.Trouble)
		}
	}
}

func TestReportsThatCannotBeRead(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.xml")
	os.WriteFile(secret, []byte(`<testsuite><testcase name="secret"/></testsuite>`), 0o644)
	for name, make := range map[string]func(at string) error{
		"cut off":   func(at string) error { return os.WriteFile(at, []byte(`<testsuite><testcase name="a"/>`), 0o644) },
		"not one":   func(at string) error { return os.WriteFile(at, []byte(`<html></html>`), 0o644) },
		"empty":     func(at string) error { return os.WriteFile(at, nil, 0o644) },
		"directory": func(at string) error { return os.Mkdir(at, 0o755) },
		"link":      func(at string) error { return os.Symlink(secret, at) },
		"missing":   func(string) error { return nil },
	} {
		dir := t.TempDir()
		if err := make(filepath.Join(dir, "junit.xml")); err != nil {
			t.Fatal(err)
		}
		if got := readReports(dir, "junit.xml"); got.Trouble == "" || len(got.Results) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	dir := t.TempDir()
	os.Symlink(filepath.Dir(secret), filepath.Join(dir, "reports"))
	clearReports(dir, "reports/*.xml")
	if _, err := os.Stat(secret); err != nil {
		t.Error("deleted a file outside of the checkout")
	}
}

func TestTwoTestsWithOneNameOnlyPassTogether(t *testing.T) {
	var got Tests
	err := got.parse(strings.NewReader(`<testsuite name="s"><testcase name="a" time="1"/><testcase name="a" time="2"><failure>no</failure></testcase><testcase name="a"/></testsuite>`))
	if err != nil || len(got.Results) != 1 || got.Results[0] != (TestResult{Group: "s", Name: "a", State: TestFailed, Seconds: 3, Said: "no"}) {
		t.Errorf("%+v, %v", got.Results, err)
	}
}

func TestNamesInASentence(t *testing.T) {
	names := []string{"a", "b", "c", "d"}
	for n, want := range []string{"", "a", "a and b", "a, b and c", "a, b and 2 more"} {
		if got := listed(names[:n], n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	if got := listed(names, 30); got != "a, b and 28 more" {
		t.Error(got)
	}
}

// reports is a check that fails the tests that the files called fail-* name, and says so in
// its report.
const reports = `checks:
  good:
    run: |
      echo ran >> LOG
      { echo '<testsuite name="s"><testcase name="always"/>'
      for f in fail-*; do test -e $f && echo "<testcase name=\"${f#fail-}\"><failure>$f is there</failure></testcase>"; done
      echo '</testsuite>'; } > junit.xml
      echo a lot of noise
      ! ls fail-* 2>/dev/null
    tests: junit.xml
stages:
  - name: fast
    checks: [good]
`

func (f *fixture) reporting() {
	f.t.Helper()
	f.write(".gitignore", "junit.xml\n")
	f.write("trib.yaml", strings.ReplaceAll(reports, "LOG", f.log))
	f.git("commit", "-q", "-m", "a check with a report")
}

func TestCommitComparesSingleTests(t *testing.T) {
	f := newFixture(t)
	f.reporting()
	f.write("fail-old", "")
	f.git("commit", "-q", "-m", "broken before")
	f.write("fail-new", "")
	out := f.refused("bad")
	if !strings.Contains(out, "2 of 3 tests failed: new and old") || !strings.Contains(out, "new passed or didn't run without your change") || strings.Contains(out, "isn't why") {
		t.Errorf("said\n%s", out)
	}
	f.git("rm", "-qf", "fail-new")
	f.write("fine", "")
	if out := f.refused("good"); !strings.Contains(out, "your change isn't why good failed") {
		t.Errorf("said\n%s", out)
	}
}

func TestWorkIsHandedBackWithTheTestThatFailed(t *testing.T) {
	first := newFixture(t)
	first.reporting()
	a, b := shareFixture(t, first)
	_, address := pooled(t, b)
	worker(t, a, address, "fast=1", 1)
	a.work("bad", "fail-login", "")
	stop := b.watch()
	err := a.land()
	stop()
	out := a.out.String()
	if !errors.Is(err, ErrReturned) || !strings.Contains(out, "good (login) failed once merged with main") ||
		!strings.Contains(out, "login (s)\nfail-login is there") || strings.Contains(out, "noise") {
		t.Errorf("%v:\n%s", err, out)
	}
	e, err := a.Explain(t.Context(), "main", "")
	if err != nil || len(e.Breaks) != 1 || len(e.Breaks[0].Checks) != 1 || !slices.Equal(e.Breaks[0].Checks[0].Tests, []string{"login"}) {
		t.Errorf("explained %+v, %v", e, err)
	}
	seen := false
	events, err := a.Events("main")
	for _, e := range events {
		seen = seen || e.Kind == CheckFailed && slices.Equal(e.Tests, []string{"login"})
	}
	if err != nil || !seen {
		t.Errorf("no event names the test: %+v, %v", events, err)
	}
}

// A report that is left from an earlier run says nothing about this one.
func TestAnOldReportDoesNotCount(t *testing.T) {
	f := newFixture(t)
	f.write(".gitignore", "junit.xml\n")
	f.git("commit", "-q", "-m", "ignore it")
	mark := filepath.Join(t.TempDir(), "mark")
	job := Job{Check: "c", Commit: f.git("rev-parse", "HEAD"), Kind: "fast", Keep: true, Tests: "junit.xml",
		Command: "test -e " + mark + ` || echo '<testsuite><testcase name="a"/></testsuite>' > junit.xml; touch ` + mark}
	for i := range 2 {
		res, err := f.backend.Run(context.Background(), job, io.Discard)
		if err != nil || !res.Passed || (len(res.Tests.Results) == 1) != (i == 0) || (res.Tests.Trouble != "") != (i == 1) {
			t.Errorf("run %d: %+v %+v, %v", i, res, res.Tests, err)
		}
	}
}
