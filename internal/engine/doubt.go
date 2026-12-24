package engine

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// Disproof is evidence that turned out to be wrong: the check passed, and then failed from
// nothing on the same commit.
type Disproof struct {
	Check  string    `json:"check"`
	Key    string    `json:"key"`
	Commit string    `json:"commit"`
	Time   time.Time `json:"time"`
}

// Flake is a check that failed and then passed with the same evidence key, so on the same
// files.
type Flake struct {
	Check string `json:"check"`
	Key   string `json:"key"`
	// Commit is what it was about. For work that was landing, that is the work and not the
	// merge that was checked, which nobody else has seen.
	Commit string    `json:"commit"`
	Branch string    `json:"branch,omitempty"` // the work, if it was landing
	By     string    `json:"by"`               // commit, land, run or clean, as in a Timing
	Time   time.Time `json:"time"`             // when it passed
	Failed int       `json:"failed"`           // how often it failed before that
	Output string    `json:"output,omitempty"` // the end of what it printed the last time it failed
}

const (
	// keepDisproved is how much disproved evidence a report carries. That is far more than
	// the recent history, where evidence comes from, should ever have.
	keepDisproved = 200
	// keepFlakes is how many flakes a report carries and a snapshot shows, and flakeOutputs
	// how many of them have what the check printed.
	keepFlakes   = 50
	flakeOutputs = 3
)

// failures is how often a check failed with one evidence key, in this process or in
// earlier tries to commit the same files.
type failures struct {
	count  int
	output string // the end of what it printed the last time
}

// hasFailed counts a failure. An environment can break and recover with the same commit
// in it, which says nothing about the check.
func (t *Trib) hasFailed(c plannedCheck, output string) {
	if c.outside {
		return
	}
	if t.failed == nil {
		t.failed = map[string]failures{}
	}
	t.failed[c.key] = failures{t.failed[c.key].count + 1, tail(output)}
}

// flake describes a check that passed on a commit after it had failed.
func (t *Trib) flake(c plannedCheck, commit string, before failures) Flake {
	f := Flake{Check: c.name, Key: c.key, Commit: commit, By: "run", Time: time.Now(), Failed: before.count, Output: before.output}
	if past, err := t.repo.past(commit); err == nil && len(past) > 0 {
		f.landing(past[0].message)
	}
	return f
}

// landing fills in which work a flake is about, if the message is that of its merge.
func (f *Flake) landing(message string) {
	if values := said(message, landedTrailer); len(values) > 0 {
		var l Landing
		l.read(values[0])
		f.By, f.Branch, f.Commit = "land", l.Branch, l.Request
	}
}

func (r *reporter) flaked(f Flake) {
	r.update(func(rep *Report) {
		all := append([]Flake{f}, slices.DeleteFunc(slices.Clone(rep.Flaky), func(old Flake) bool { return old.Key == f.Key })...)
		all = all[:min(len(all), keepFlakes)]
		for i := range all[min(len(all), flakeOutputs):] {
			all[flakeOutputs+i].Output = ""
		}
		rep.Flaky = all
	})
}

// disproving adds to what is disproved.
func disproving(old, wrong []Disproof) []Disproof {
	all := slices.Clone(wrong)
	for _, d := range old {
		if !slices.ContainsFunc(wrong, func(w Disproof) bool { return w.Key == d.Key }) {
			all = append(all, d)
		}
	}
	return all[:min(len(all), keepDisproved)]
}

// disproved says whether evidence with a key turned out to be wrong for a stage, and the
// check hasn't passed from nothing on those files since.
func (t *Trib) disproved(stage, key string) bool {
	all, ok := t.live.disproofs(stage)
	if !ok {
		rep, _ := t.repo.report(stage) // like what else it says, this can get lost
		all = rep.Disproved
	}
	return slices.ContainsFunc(all, func(d Disproof) bool { return d.Key == key })
}

// disproofs also says whether this reports on the stage. If not, others may know more.
func (r *reporter) disproofs(stage string) (all []Disproof, ok bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.report.Disproved, r.stage == stage
}

// doubts says whether a check has to run from nothing, whatever says that it passed.
func (t *Trib) doubts(c plannedCheck) bool {
	return t.live.distrusts(c.name) || t.disproved(c.kind, c.key)
}

// flakes returns the flakes of a stage's checks, newest first: the reported ones, and those
// that evidence on the way to a commit mentions.
func (t *Trib) flakes(head string, stage Stage, reported []Flake) ([]Flake, error) {
	past, err := t.repo.past(head)
	if err != nil {
		return nil, err
	}
	all, known := []Flake{}, map[string]bool{}
	add := func(f Flake) {
		if !known[f.Key] && slices.Contains(stage.Checks, f.Check) {
			known[f.Key] = true
			all = append(all, f)
		}
	}
	for _, f := range reported {
		add(f)
	}
	for _, c := range past {
		for _, e := range parseTrailers(c.message) {
			if e.failed == 0 {
				continue
			}
			f := Flake{Check: e.check, Key: e.key, Commit: c.sha, By: "commit", Failed: e.failed}
			f.Time, _ = time.Parse(time.RFC3339, c.date)
			f.landing(c.message)
			add(f)
		}
	}
	slices.SortStableFunc(all, func(a, b Flake) int { return b.Time.Compare(a.Time) })
	return all[:min(len(all), keepFlakes)], nil
}

func (f Flake) where() string {
	switch f.By {
	case "land":
		return "while landing " + f.Branch
	case "commit":
		return "before " + short(f.Commit) + " was committed"
	case "clean":
		return "when " + short(f.Commit) + " was checked from nothing"
	}
	return "on " + short(f.Commit)
}

// explain says it in the way of trib explain, for hooks. Nothing has to be mended for the
// work to go on, so trib explain leaves it out.
func (f Flake) explain(stage string, config *Config) Break {
	return Break{Kind: "flaky", Stage: stage, Branch: f.Branch, Commit: f.Commit, Since: &f.Time, Output: f.Output,
		Why:       fmt.Sprintf("%s failed and then passed on the same files, %s", f.Check, f.where()),
		Checks:    brokenChecks(config, []string{f.Check}),
		Reproduce: append([]string{"git worktree add --detach ../" + short(f.Commit) + " " + f.Commit, "cd ../" + short(f.Commit)}, commandsOf(config, []string{f.Check})...)}
}

// sayFlaky lists which checks of a stage failed and then passed, the worst first.
func sayFlaky(out io.Writer, s StageSnapshot) error {
	if len(s.Flaky) == 0 {
		return nil
	}
	by := map[string][]Flake{}
	var names []string
	for _, f := range s.Flaky {
		if by[f.Check] == nil {
			names = append(names, f.Check)
		}
		by[f.Check] = append(by[f.Check], f)
	}
	slices.SortStableFunc(names, func(a, b string) int { return len(by[b]) - len(by[a]) })
	fmt.Fprintf(out, "%s, checks that failed and then passed on the same files\n", s.Name)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  check\ttimes\tlast\twhere")
	for _, name := range names {
		last := by[name][0]
		fmt.Fprintf(w, "  %s\t%d\t%s\t%s\n", name, len(by[name]), last.Time.Local().Format("2006-01-02 15:04"), strings.TrimPrefix(last.where(), "on "))
	}
	return w.Flush()
}
