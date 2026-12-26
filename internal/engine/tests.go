package engine

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Test tools can write down how each test went. Nearly all of them know the format that JUnit
// started. A check that says where its report is lets trib name the test that failed.

const (
	// mostReport is how much of a check's reports trib reads. They come from the code that is
	// being checked, so nothing about them can be relied on.
	mostReport = 64 << 20
	// mostResults is how many tests that is for.
	mostResults = 50000
	// mostSaid is how much is kept of what a test that failed printed, and mostReason of why
	// one was skipped.
	mostSaid   = 4 << 10
	mostReason = 300
	// mostNamed is how many failed tests of a check a report or an event names.
	mostNamed = 20
)

// TestState is how a test went.
type TestState string

const (
	TestPassed  TestState = "passed"
	TestFailed  TestState = "failed"
	TestSkipped TestState = "skipped"
)

// TestResult is what a report says about one test.
type TestResult struct {
	Group   string    `json:"group,omitempty"` // its package, class or file, as the tool calls it
	Name    string    `json:"name"`
	State   TestState `json:"state"`
	Seconds float64   `json:"seconds,omitempty"`
	Said    string    `json:"said,omitempty"` // the end of what it printed if it failed, or why it was skipped
}

// Tests is what the reports of one run of a check say.
type Tests struct {
	Results []TestResult `json:"results,omitempty"`
	// Trouble is why there are none, if there should be.
	Trouble string `json:"trouble,omitempty"`

	seen map[[2]string]int // where the result of each test is, while they are read
}

// same says whether two results are about the same test.
func (r TestResult) same(o TestResult) bool { return r.Group == o.Group && r.Name == o.Name }

// failed returns the tests that failed. If a part of a test did, the test itself says nothing
// more, so it is left out.
func (t *Tests) failed() (found []TestResult) {
	if t == nil {
		return nil
	}
	whole := map[[2]string]bool{}
	for _, r := range t.Results {
		if r.State != TestFailed {
			continue
		}
		for i, c := range r.Name {
			if c == '/' {
				whole[[2]string{r.Group, r.Name[:i]}] = true
			}
		}
	}
	for _, r := range t.Results {
		if r.State == TestFailed && !whole[[2]string{r.Group, r.Name}] {
			found = append(found, r)
		}
	}
	return found
}

// testNames has the names of some tests, but not of too many.
func testNames(tests []TestResult) (names []string) {
	for _, r := range tests[:min(len(tests), mostNamed)] {
		names = append(names, oneLine(r.Name, 200))
	}
	return names
}

// listed names a few tests in a sentence.
func listed(names []string, all int) string {
	const most = 3
	if all <= most && len(names) == all {
		if all < 2 {
			return strings.Join(names, "")
		}
		return strings.Join(names[:all-1], ", ") + " and " + names[all-1]
	}
	names = names[:min(len(names), most-1)]
	return fmt.Sprintf("%s and %d more", strings.Join(names, ", "), all-len(names))
}

// clearReports deletes what an earlier run left, so that it can't be taken for a new report.
// Nothing outside of the checkout can be reached, whatever links the code has in it.
func clearReports(dir, pattern string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	found, err := fs.Glob(root.FS(), pattern)
	for _, name := range found {
		if gone := root.Remove(name); gone != nil {
			err = errors.Join(err, gone)
		}
	}
	return err
}

// readReports reads what a check wrote. Whatever is wrong with that is no reason to fail it.
func readReports(dir, pattern string) *Tests {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return &Tests{Trouble: err.Error()}
	}
	defer root.Close()
	found, err := fs.Glob(root.FS(), pattern)
	if err != nil {
		return &Tests{Trouble: err.Error()}
	}
	if len(found) == 0 {
		return &Tests{Trouble: fmt.Sprintf("it wrote no test report at %s", pattern)}
	}
	t, left := &Tests{}, int64(mostReport)
	for _, name := range found {
		if err := t.add(root, name, &left); err != nil {
			// Half of a report could hide what failed.
			return &Tests{Trouble: oneLine(fmt.Sprintf("couldn't read its test report %s: %v", name, err), mostReason)}
		}
	}
	return t
}

func (t *Tests) add(root *os.Root, name string, left *int64) error {
	// Opening a pipe would wait for somebody to write to it.
	if info, err := root.Stat(name); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("it isn't a file")
	} else if *left -= info.Size(); *left < 0 {
		return fmt.Errorf("the reports have more than %d MB", mostReport>>20)
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return t.parse(io.LimitReader(f, mostReport))
}

// parse reads one report, a test at a time.
func (t *Tests) parse(r io.Reader) error {
	in := xml.NewDecoder(r)
	in.CharsetReader = func(charset string, r io.Reader) (io.Reader, error) {
		return r, nil // names in it may look odd, but are the same each time
	}
	var suites []string
	began := false
	for {
		token, err := in.Token()
		if errors.Is(err, io.EOF) {
			if !began {
				return errors.New("it has no test suites")
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch e := token.(type) {
		case xml.EndElement:
			if e.Name.Local == "testsuite" && len(suites) > 0 {
				suites = suites[:len(suites)-1]
			}
		case xml.StartElement:
			switch e.Name.Local {
			case "testsuites":
				began = true
			case "testsuite":
				began = true
				suites = append(suites, attribute(e, "name"))
			case "testcase":
				if len(t.Results) == mostResults {
					return fmt.Errorf("it has more than %d tests", mostResults)
				}
				suite := ""
				if len(suites) > 0 {
					suite = suites[len(suites)-1]
				}
				if err := t.testcase(in, e, suite); err != nil {
					return err
				}
			}
		}
	}
}

type reportedOutcome struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

func (o reportedOutcome) said() string {
	text := strings.TrimSpace(o.Text)
	if o.Message != "" && !strings.Contains(text, o.Message) {
		text = strings.TrimSpace(o.Message + "\n" + text)
	}
	return strings.ToValidUTF8(text, "?")
}

func (t *Tests) testcase(in *xml.Decoder, e xml.StartElement, suite string) error {
	var c struct {
		Failures []reportedOutcome `xml:"failure"`
		Errors   []reportedOutcome `xml:"error"`
		Skipped  *reportedOutcome  `xml:"skipped"`
	}
	if err := in.DecodeElement(&c, &e); err != nil {
		return err
	}
	r := TestResult{Name: strings.ToValidUTF8(attribute(e, "name"), "?"), State: TestPassed}
	// The class is the package, class or file for most tools. Jest repeats the name there, and
	// node always says "test".
	r.Group = attribute(e, "classname")
	if r.Group == "" || r.Group == r.Name || r.Group == "test" {
		r.Group = suite
	}
	r.Group = strings.ToValidUTF8(r.Group, "?")
	if s, err := strconv.ParseFloat(attribute(e, "time"), 64); err == nil && s > 0 && s < 1e7 {
		r.Seconds = s
	}
	switch wrong := slices.Concat(c.Failures, c.Errors); {
	case len(wrong) > 0:
		r.State = TestFailed
		var said []string
		for _, o := range wrong {
			said = append(said, o.said())
		}
		r.Said = strings.TrimSpace(strings.Join(said, "\n"))
		if cut := len(r.Said) - mostSaid; cut > 0 {
			r.Said = strings.ToValidUTF8("[...]\n"+r.Said[cut:], "?")
		}
	case c.Skipped != nil:
		r.State = TestSkipped
		r.Said = oneLine(c.Skipped.said(), mostReason)
	}
	// Some tools allow two tests with one name. Together they only pass if both do.
	id := [2]string{r.Group, r.Name}
	if i, ok := t.seen[id]; ok {
		old := &t.Results[i]
		if r.State == TestFailed && old.State != TestFailed || r.State == TestPassed && old.State == TestSkipped {
			old.State, old.Said = r.State, r.Said
		}
		old.Seconds += r.Seconds
		return nil
	}
	if t.seen == nil {
		t.seen = map[[2]string]int{}
	}
	t.seen[id] = len(t.Results)
	t.Results = append(t.Results, r)
	return nil
}

func attribute(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// failureOf is what people read about a check that failed: what its tests printed if the
// report has that, and otherwise all of its output.
func failureOf(tests *Tests, output string) string {
	failed := tests.failed()
	if len(failed) == 0 {
		return output
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d of %d tests failed\n", len(failed), len(tests.Results))
	for _, r := range failed[:min(len(failed), mostNamed)] {
		fmt.Fprintf(&b, "\n%s", r.Name)
		if r.Group != "" {
			fmt.Fprintf(&b, " (%s)", r.Group)
		}
		b.WriteByte('\n')
		if r.Said != "" {
			fmt.Fprintf(&b, "%s\n", r.Said)
		}
	}
	if more := len(failed) - mostNamed; more > 0 {
		fmt.Fprintf(&b, "\nand %d more\n", more)
	}
	return b.String()
}

// failedTests are the names of tests that failed, by check.
type failedTests map[string][]string

func testsOf(failed []plannedCheck) failedTests {
	var found failedTests
	for _, c := range failed {
		if tests := testNames(c.tests.failed()); len(tests) > 0 {
			if found == nil {
				found = failedTests{}
			}
			found[c.name] = tests
		}
	}
	return found
}

func withTests(checks []BrokenCheck, tests failedTests) []BrokenCheck {
	for i := range checks {
		checks[i].Tests = tests[checks[i].Name]
	}
	return checks
}

// withNames is how a sentence mentions a check of which some tests failed.
func withNames(check string, tests []string, all int) string {
	if len(tests) == 0 {
		return check
	}
	return fmt.Sprintf("%s (%s)", check, listed(tests, all))
}

func namesWithTests(failed []plannedCheck) (found []string) {
	for _, c := range failed {
		tests := c.tests.failed()
		found = append(found, withNames(c.name, testNames(tests), len(tests)))
	}
	return found
}
