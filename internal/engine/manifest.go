package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

// Manifest is what putting a commit in an environment would change there, and how far
// each part of that can be trusted. It is all that a person needs to decide.
//
// A tool can read it as JSON. ADAPTERS.md says how one could add to it.
type Manifest struct {
	Version int    `json:"version"`
	Stage   string `json:"stage"`
	After   string `json:"after"` // the stage that commits pass before they come here
	From    string `json:"from"`  // the commit that runs there, or empty if that isn't known
	To      Commit `json:"to"`
	// Back is set if To is older than From, and then Changes are what would be taken away.
	Back    bool     `json:"back,omitempty"`
	Changes []Change `json:"changes"` // newest first; a merged branch is one
	// Proof is how To got through the stages before this one.
	Proof []Proof `json:"proof"`
	// Look has what deserves a look before deciding, in a sentence each.
	Look  []string `json:"look"`
	Files int      `json:"files"` // how many differ in the end, whatever happened between
	Added int      `json:"added"` // lines
	Cut   int      `json:"cut"`
	// Verification is the preceding stage's verdict for To and each preview candidate.
	Verification Verification `json:"verification"`
	// Choices include skipped commits so they can be inspected.
	Choices []Choice `json:"choices"`
	// Refused says why To can't go there, if it can't.
	Refused string `json:"refused,omitempty"`
	// Hotfix is set if To is a hotfix, on top of what runs there and not on the branch.
	Hotfix bool `json:"hotfix,omitempty"`
	// Hotfixes are the ones that run there or are about to, and how To has them, newest first.
	Hotfixes []Hotfix `json:"hotfixes,omitempty"`
}

type Choice struct {
	Commit
	Verification Verification `json:"verification"`
}

// Change is one piece of work that reaches an environment.
type Change struct {
	Commit
	// Made has who wrote it, people and agents, as its commits say.
	Made  []string `json:"made"`
	Files []string `json:"files"`
	Added int      `json:"added"`
	Cut   int      `json:"cut"`
	Proof []Proof  `json:"proof"`
	// Gone says that something later in the same range took it out again.
	Gone string `json:"gone,omitempty"`
}

// Proof is what is known about one check, or about one stage if it has an environment.
type Proof struct {
	Name string `json:"name"`
	// By is one of:
	//   commit  whoever made it ran it with trib commit
	//   land    trib ran it before landing the work
	//   run     trib ran it afterwards
	//   later   it only passed on a later commit, with this one in it
	//   skipped a hotfix went without it
	//   none    nothing says that it passed
	By     ProofKind  `json:"by"`
	Commit string     `json:"commit,omitempty"` // where it passed
	Time   *time.Time `json:"time,omitempty"`
}

// mostChanges is how many changes a manifest lists.
const mostChanges = 200

// numbers reads a line of git's --numstat.
func numbers(line string) (file string, added, cut int, ok bool) {
	f := strings.SplitN(line, "\t", 3)
	if len(f) != 3 {
		return "", 0, 0, false
	}
	added, _ = strconv.Atoi(f[0]) // it is - for a binary file
	cut, _ = strconv.Atoi(f[1])
	return f[2], added, cut, true
}

// mainline lists the commits that a branch has been at, from a commit back.
func (r Repo) mainline(ref string) ([]string, error) {
	out, err := r.git("rev-list", "--first-parent", ref)
	return strings.Fields(out), err
}

// Manifest says what would change if a stage's environment ran a commit of the branch.
// Without a commit, it takes the newest one that passed the stage before.
func (t *Trib) Manifest(ref, stageName, commit string) (*Manifest, error) {
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(stageName)
	if err != nil {
		return nil, err
	}
	if stage.Environment == "" {
		return nil, fmt.Errorf("%s has no environment, so nothing can be promoted to it", stage.Name)
	}
	before, _ := config.Before(stage)
	line, err := t.repo.mainline(ref)
	if err != nil {
		return nil, err
	}
	passes, err := t.repo.stagePasses(before)
	if err != nil {
		return nil, err
	}
	passed := passes.latest
	_, from, err := t.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return nil, err
	}
	tip, err := t.repo.hotfixTip(stage.Name)
	if err != nil {
		return nil, err
	}
	fixes, err := t.hotfixes(ref, stage.Name, tip)
	if err != nil {
		return nil, err
	}
	if commit == "" && fixes != nil && !fixes.Fixes[0].Live {
		commit = tip // somebody is in a hurry
	}
	if commit == "" {
		commit = passed
	}
	if commit == "" {
		return nil, fmt.Errorf("nothing has passed %s yet, so there is nothing to promote", before.Name)
	}
	to, err := t.repo.commit(commit)
	if err != nil {
		return nil, fmt.Errorf("there is no commit %s here", commit)
	}
	fix, why, err := t.refuseHotfixes(ref, stage.Name, from, to)
	if err != nil {
		return nil, err
	}
	on := line // what the branch has been at, for finding the way from one commit to another
	if fix {
		if on, err = t.repo.mainline(to); err != nil {
			return nil, err
		}
	}
	at := slices.Index(on, to)
	if at < 0 {
		return nil, fmt.Errorf("%s was never the newest commit on %s, so it can't be promoted", short(to), ref)
	}
	m := &Manifest{Version: 1, Stage: stage.Name, After: before.Name, From: from, Changes: []Change{}, Look: []string{}}
	m.Verification = passes.verdict(line, to)
	if fix {
		m.Verification = VerificationHotfix
	}
	if m.Hotfix, m.Refused = fix, why; !fix && why == "" {
		m.Refused = passes.refusal(line, before, to, ref)
	}
	if fixes != nil {
		m.Hotfixes = fixes.Fixes
		for i := range m.Hotfixes {
			f := &m.Hotfixes[i]
			// This is about the commit that would go there, and not the newest one.
			if f.In, f.How, err = t.repo.mended(f.SHA, fixes.Base, to); err != nil {
				return nil, err
			}
			if fix {
				f.In, f.How = "", ""
			}
		}
	}
	if start := slices.Index(line, passed); start >= 0 {
		choices, err := t.repo.history(passed, 0, 50)
		if err != nil {
			return nil, err
		}
		for _, c := range choices {
			m.Choices = append(m.Choices, Choice{c, passes.verdict(line, c.SHA)})
		}
	}
	if fixes != nil {
		var also []Choice
		for _, f := range fixes.Fixes {
			also = append(also, Choice{f.Commit, VerificationHotfix})
		}
		m.Choices = append(also, m.Choices...)
	}
	if it, err := t.repo.history(to, 0, 1); err != nil {
		return nil, err
	} else {
		m.To = it[0]
	}
	history := map[string]stagePasses{before.Name: passes}
	runs := map[string]Timing{} // what trib ran on a commit, by stage and commit
	for _, s := range config.Stages {
		rep, err := t.repo.report(s.Name)
		if err != nil {
			return nil, err
		}
		for _, timing := range rep.Timings {
			good := !slices.ContainsFunc(timing.Checks, func(c CheckTime) bool { return c.State != "passed" })
			if _, ok := runs[s.Name+" "+timing.Commit]; !ok && good {
				runs[s.Name+" "+timing.Commit] = timing
			}
		}
		if s.Name == stage.Name {
			break
		}
	}
	found, _, err := t.repo.evidence(to)
	if err != nil {
		return nil, err
	}
	mine := config
	if fix {
		// It had to pass what was asked for then, and its own stage may be new.
		if mine, err = t.repo.config(to); err != nil {
			return nil, err
		}
	}
	if m.Proof, err = t.proofs(mine, stage, on, to, found, runs, history); err != nil {
		return nil, err
	}

	was := slices.Index(on, from)
	low, high := from, to
	if was < 0 && from != "" {
		// Hotfixes run there. Either they are on the way back, or the branch parts before them.
		theirs, err := t.repo.mainline(from)
		if err != nil {
			return nil, err
		}
		if back := slices.Index(theirs, to); back > 0 {
			on, was, at = theirs, 0, back
		} else if base, own, err := t.repo.offLine(from, ref); err != nil {
			return nil, err
		} else if len(own) > 0 && base != "" {
			was, low = slices.Index(on, base), base
		}
	}
	if was >= 0 && was < at {
		m.Back, low, high = true, to, from
	}
	if was < 0 {
		m.Look = append(m.Look, fmt.Sprintf("It isn't known what %s runs now, so this can't say what would change.", stage.Name))
		return m, nil
	}
	if from == to {
		return m, nil
	}
	if err := t.changes(m, config, on, low, high, runs, history); err != nil {
		return nil, err
	}
	out, err := t.repo.git("diff", "--no-ext-diff", "--no-renames", "--numstat", from, to)
	if err != nil {
		return nil, err
	}
	for l := range strings.Lines(out) {
		if _, added, cut, ok := numbers(strings.TrimSuffix(l, "\n")); ok {
			m.Files, m.Added, m.Cut = m.Files+1, m.Added+added, m.Cut+cut
		}
	}
	if err := t.lookFor(m, config, stage, from, to); err != nil {
		return nil, err
	}
	m.lookAtHotfixes()
	return m, nil
}

func (v stagePasses) verdict(line []string, commit string) Verification {
	if v.verified(commit) {
		return VerificationVerified
	}
	if good := slices.Index(line, v.latest); good >= 0 && slices.Index(line, commit) > good {
		return VerificationSuperseded
	}
	return VerificationUnverified
}

// refusal says why a commit can't go to a stage, if it can't. The line is where the branch
// has been, newest first.
func (v stagePasses) refusal(line []string, before Stage, commit, ref string) string {
	passed := v.latest
	at, good := slices.Index(line, commit), slices.Index(line, passed)
	switch {
	case at < 0:
		return fmt.Sprintf("%s was never the newest commit on %s", short(commit), ref)
	case passed == "" || good < 0:
		return "nothing has passed " + before.Name + " yet"
	case at < good:
		return fmt.Sprintf("%s hasn't passed %s", short(commit), before.Name)
	case !v.verified(commit):
		return fmt.Sprintf("%s has no recorded pass for %s. Only a later commit (%s) is known to have passed", short(commit), before.Name, short(passed))
	}
	return ""
}

// proofs says how a commit got through the stages before one.
func (t *Trib) proofs(config *Config, until Stage, line []string, commit string, found map[string]string, runs map[string]Timing, history map[string]stagePasses) ([]Proof, error) {
	proofs := []Proof{}
	skipped, _, err := t.repo.skips(commit)
	if err != nil {
		return nil, err
	}
	var since hotfixReport
	if len(skipped) > 0 {
		if err := t.repo.readReport(protocol.Hotfixes+until.Name, &since); err != nil {
			return nil, err
		}
	}
	for _, s := range config.Stages {
		if s.Name == until.Name {
			break
		}
		passes, ok := history[s.Name]
		if !ok {
			var err error
			passes, err = t.repo.stagePasses(s)
			if err != nil {
				return nil, err
			}
			history[s.Name] = passes
		}
		tagged := passes.latest
		verdict := passes.verdict(line, commit)
		ran, here := runs[s.Name+" "+commit]
		if s.Environment != "" {
			p := Proof{Name: s.Name, By: ProofNone}
			switch verdict {
			case VerificationVerified:
				p.By, p.Commit = ProofRun, commit
				if here {
					p.Time = &ran.Time
				}
			case VerificationSuperseded:
				p.By, p.Commit = ProofLater, tagged
			case VerificationUnverified, VerificationHotfix:
				// No recorded environment pass.
			}
			proofs = append(proofs, p)
			continue
		}
		checks, err := t.planChecks(config, s, commit, found)
		if err != nil {
			return nil, err
		}
		for _, c := range checks {
			p := Proof{Name: c.name, By: ProofNone}
			i := slices.IndexFunc(ran.Checks, func(r CheckTime) bool { return r.Name == c.name })
			switch {
			case c.evidence != "":
				p.By, p.Commit = ProofCommit, c.evidence
				if landed, err := t.repo.landed(c.evidence); err != nil {
					return nil, err
				} else if landed {
					p.By = ProofLand
				}
			case i >= 0:
				p.By, p.Commit, p.Time = ProofRun, commit, &ran.Time
			case verdict == VerificationVerified:
				p.By, p.Commit = ProofRun, commit
			case verdict == VerificationSuperseded:
				p.By, p.Commit = ProofLater, tagged
			}
			if p.By == ProofNone && slices.Contains(skipped, c.name) {
				p.By = ProofSkipped
				if run := since.run(commit); run != nil && slices.ContainsFunc(run.Checks, func(r CheckStatus) bool { return r.Name == c.name && r.State == "passed" }) {
					p.By, p.Commit, p.Time = ProofRun, commit, run.Ended
				}
			}
			proofs = append(proofs, p)
		}
	}
	return proofs, nil
}

// landed says whether trib made a commit to land some work.
func (r Repo) landed(commit string) (bool, error) {
	out, err := r.git("log", "-1", "--format="+trailers(landedTrailer), commit)
	return out != "", err
}

// changes lists what is on the branch after one commit, up to another.
func (t *Trib) changes(m *Manifest, config *Config, line []string, low, high string, runs map[string]Timing, history map[string]stagePasses) error {
	n := slices.Index(line, low) - slices.Index(line, high)
	list, err := t.repo.history(high, 0, min(n, mostChanges))
	if err != nil {
		return err
	}
	if n > mostChanges {
		m.Look = append(m.Look, fmt.Sprintf("There are %d changes, and only the newest %d are listed.", n, mostChanges))
	}
	made, err := t.repo.makers(low, high)
	if err != nil {
		return err
	}
	files, err := t.repo.touched(low, high)
	if err != nil {
		return err
	}
	// Evidence is about files and not about a commit, so what is known now will do for all.
	found, _, err := t.repo.evidence(high)
	if err != nil {
		return err
	}
	at := map[string]int{}
	for _, c := range list {
		at[c.SHA] = len(m.Changes)
		change := Change{Commit: c, Made: made[c.SHA], Files: []string{}, Proof: []Proof{}}
		for _, f := range files[c.SHA] {
			change.Files, change.Added, change.Cut = append(change.Files, f.name), change.Added+f.added, change.Cut+f.cut
		}
		// What it had to pass is what the project asked for then.
		then, err := t.repo.config(c.SHA)
		if err != nil {
			then = config
		}
		first := Stage{}
		if len(then.Stages) > 1 {
			first = then.Stages[1]
		}
		if change.Proof, err = t.proofs(then, first, line, c.SHA, found, runs, history); err != nil {
			return err
		}
		m.Changes = append(m.Changes, change)
	}
	// The oldest first, because something can be put back and taken out again.
	for _, c := range slices.Backward(list) {
		gone := func(why string, commits ...string) {
			for _, sha := range commits {
				if i, ok := at[sha]; ok {
					m.Changes[i].Gone = why
				}
			}
		}
		gone("quarantined in "+short(c.SHA), c.Quarantined...)
		gone("", c.Back...)
		if c.Reverts != "" {
			gone("reverted in "+short(c.SHA), c.Reverts)
		}
	}
	return nil
}

// makers says who wrote each piece of work between two commits, by the commit that landed
// it. Agents tend to be named as co-authors.
func (r Repo) makers(low, high string) (map[string][]string, error) {
	out, err := r.git("log", "--format=%H%x00%P%x00%an%x00%(trailers:key=Co-Authored-By,valueonly,separator=%x01)", low+".."+high)
	if err != nil {
		return nil, err
	}
	type entry struct {
		parents []string
		names   []string
	}
	all := map[string]entry{}
	for l := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(l, "\n"), "\x00", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("unexpected output from git log: %q", l)
		}
		e := entry{parents: strings.Fields(f[1]), names: []string{f[2]}}
		for with := range strings.SplitSeq(f[3], "\x01") {
			name, _, _ := strings.Cut(with, "<")
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			if strings.HasPrefix(name, e.names[0]+" ") {
				e.names = e.names[1:] // an agent that commits as itself
			}
			e.names = append(e.names, name)
		}
		all[f[0]] = e
	}
	made := map[string][]string{}
	taken := map[string]bool{}
	var line []string
	for at := high; at != low; {
		e, ok := all[at]
		if !ok || len(e.parents) == 0 {
			break
		}
		line = append(line, at)
		at = e.parents[0]
	}
	// The oldest first, since what a branch builds on belongs to whoever landed it before.
	for _, landed := range slices.Backward(line) {
		var names []string
		merges := len(all[landed].parents) > 1
		todo := []string{landed}
		for len(todo) > 0 {
			sha := todo[0]
			todo = todo[1:]
			e, ok := all[sha]
			if !ok || taken[sha] || sha != landed && slices.Contains(line, sha) {
				continue
			}
			taken[sha] = true
			if !merges || sha != landed { // whoever merges didn't write it
				for _, name := range e.names {
					if !slices.Contains(names, name) {
						names = append(names, name)
					}
				}
			}
			todo = append(todo, e.parents...)
		}
		if len(names) == 0 {
			names = all[landed].names
		}
		made[landed] = names
	}
	return made, nil
}

type touchedFile struct {
	name       string
	added, cut int
}

// touched says which files each piece of work between two commits changed.
func (r Repo) touched(low, high string) (map[string][]touchedFile, error) {
	out, err := r.git("log", "--first-parent", "-m", "--no-ext-diff", "--no-renames", "--numstat", "--format=%x00%H", low+".."+high)
	if err != nil {
		return nil, err
	}
	files := map[string][]touchedFile{}
	for entry := range strings.SplitSeq(out, "\x00") {
		sha, rest, _ := strings.Cut(entry, "\n")
		for l := range strings.Lines(rest) {
			if name, added, cut, ok := numbers(strings.TrimSuffix(l, "\n")); ok {
				files[sha] = append(files[sha], touchedFile{name, added, cut})
			}
		}
	}
	return files, nil
}

// lookFor finds what in a manifest deserves a look.
func (t *Trib) lookFor(m *Manifest, config *Config, stage Stage, from, to string) error {
	say := func(format string, args ...any) { m.Look = append(m.Look, fmt.Sprintf(format, args...)) }
	specs := append([]string{":(top)" + cfg.File}, pathspecs(stage.Notice)...)
	if !slices.ContainsFunc(stage.Notice, func(p string) bool { return !strings.HasPrefix(p, "!") }) {
		specs = specs[:1]
	}
	out, err := t.repo.git(append([]string{"diff", "--name-only", "--no-renames", "--no-ext-diff", "-z", from, to, "--"}, specs...)...)
	if err != nil {
		return err
	}
	if names := strings.Split(strings.Trim(out, "\x00"), "\x00"); names[0] != "" {
		more := ""
		if len(names) > 6 {
			names, more = names[:6], fmt.Sprintf(" and %d more", len(names)-6)
		}
		say("It changes %s%s.", strings.Join(names, ", "), more)
	}
	if !m.Back {
		if same, err := t.sameAs(config, from, to); err != nil {
			return err
		} else if same == to {
			say("It only changes files that never need a build, so it needn't go there.")
		}
	}
	var unproven, gone int
	for _, c := range m.Changes {
		if slices.ContainsFunc(c.Proof, func(p Proof) bool { return p.By == ProofNone }) {
			unproven++
		}
		if c.Gone != "" {
			gone++
		}
	}
	if unproven > 0 {
		say("Nothing says that %s passed the checks.", plural(unproven, "change"))
	}
	if gone > 0 {
		say("%s in this range %s taken out again, so %s in it.", plural(gone, "change"), was(gone), aint(gone))
	}
	for _, p := range m.Proof {
		if p.By == ProofLater {
			say("%s has no recorded pass on this commit. It passed on %s, which has more in it.", p.Name, short(p.Commit))
		}
	}
	for _, s := range config.Stages {
		if s.Name == stage.Name {
			break
		}
		rep, err := t.repo.report(s.Name)
		if err != nil {
			return err
		}
		if rep.Clean != nil && len(rep.Clean.Failed) > 0 {
			say("%s failed when it was last run from nothing, on %s.", strings.Join(rep.Clean.Failed, " and "), short(rep.Clean.Commit))
		}
		if s.Environment != "" && rep.Error != "" {
			say("%s can't be checked right now: %s", s.Name, rep.Error)
		} else if rep.State == "failed" {
			say("%s is failing on %s.", s.Name, short(rep.Target))
		}
	}
	return nil
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func was(n int) string {
	if n == 1 {
		return "was"
	}
	return "were"
}

func aint(n int) string {
	if n == 1 {
		return "it isn't"
	}
	return "they aren't"
}

// say prints a proof in a few words.
func (p Proof) say(commit string) string {
	switch p.By {
	case "commit":
		return p.Name + " passed before committing"
	case "land":
		return p.Name + " passed before landing"
	case "run":
		return p.Name + " passed"
	case "later":
		return p.Name + " passed later, on " + short(p.Commit)
	}
	if p.By == "skipped" {
		return p.Name + " skipped"
	}
	return p.Name + " not proven"
}

// brief says how something was proven, taking checks that were the same way together.
func brief(proofs []Proof, commit string) string {
	var said []string
	names, words := map[string][]string{}, []string{}
	for _, p := range proofs {
		word := strings.TrimPrefix(p.say(commit), p.Name+" ")
		if names[word] == nil {
			words = append(words, word)
		}
		names[word] = append(names[word], p.Name)
	}
	for _, w := range words {
		said = append(said, strings.Join(names[w], ", ")+" "+w)
	}
	return strings.Join(said, "; ")
}

func (m *Manifest) say(out io.Writer) {
	switch {
	case m.From == "":
		fmt.Fprintf(out, "%s would run %s %s\n", m.Stage, short(m.To.SHA), m.To.Title)
	case m.From == m.To.SHA:
		fmt.Fprintf(out, "%s already runs %s %s\n", m.Stage, short(m.To.SHA), m.To.Title)
	case m.Back:
		fmt.Fprintf(out, "%s would go back from %s to %s %s\n", m.Stage, short(m.From), short(m.To.SHA), m.To.Title)
	default:
		fmt.Fprintf(out, "%s would go from %s to %s %s\n", m.Stage, short(m.From), short(m.To.SHA), m.To.Title)
	}
	if m.Refused != "" {
		fmt.Fprintf(out, "  it can't be promoted: %s\n", m.Refused)
	}
	if len(m.Changes) > 0 {
		fmt.Fprintf(out, "  %s, %s, +%d -%d\n", plural(len(m.Changes), "change"), plural(m.Files, "file"), m.Added, m.Cut)
	}
	fmt.Fprintf(out, "  %s on %s: %s\n", short(m.To.SHA), m.After, m.Verification)
	if len(m.Proof) > 0 {
		fmt.Fprintf(out, "  %s\n", brief(m.Proof, m.To.SHA))
	}
	if len(m.Look) > 0 {
		fmt.Fprint(out, "\nworth a look:\n")
		for _, l := range m.Look {
			fmt.Fprintf(out, "  %s\n", l)
		}
	}
	if len(m.Changes) > 0 {
		if m.Back {
			fmt.Fprint(out, "\nit would take away:\n")
		} else {
			fmt.Fprint(out, "\nit would bring:\n")
		}
	}
	for _, c := range m.Changes {
		how := brief(c.Proof, c.SHA)
		if c.Gone != "" {
			how = c.Gone
		}
		if how != "" {
			how = "\n           " + how
		}
		fmt.Fprintf(out, "  %s %s\n           %s, %s, +%d -%d%s\n", short(c.SHA), c.Title, strings.Join(c.Made, " with "), plural(len(c.Files), "file"), c.Added, c.Cut, how)
	}
}

// mostDiff is how much of a diff the page shows.
const mostDiff = 1 << 20

// Diff returns the difference between two commits that the branch has been at.
func (t *Trib) Diff(ctx context.Context, ref, from, to string) (string, error) {
	if !isID(from) || !isID(to) {
		return "", errors.New("a diff needs two full commit hashes")
	}
	line, err := t.repo.mainline(ref)
	if err != nil {
		return "", err
	}
	for _, commit := range []string{from, to} {
		if slices.Contains(line, commit) {
			continue
		}
		// It can be a hotfix.
		if fix, err := t.repo.isHotfix(commit); err != nil {
			return "", err
		} else if !fix {
			return "", errors.New("those commits aren't on the branch")
		}
	}
	out, err := t.repo.commands().Run(ctx, "diff", "--no-ext-diff", "--no-textconv", from, to)
	if len(out) > mostDiff {
		out = out[:mostDiff] + "\n\nThe rest is too long to show here.\n"
	}
	return out, err
}
