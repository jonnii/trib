package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Explanation is all that someone, or some tool, needs to act on what is broken.
type Explanation struct {
	Repo   string    `json:"repo"`
	Branch string    `json:"branch"`
	Commit string    `json:"commit"` // the branch's newest
	Taken  time.Time `json:"taken"`
	Breaks []Break   `json:"breaks"` // most urgent first
}

// Break is one thing that somebody has to mend.
type Break struct {
	// Kind is one of:
	//   broken       a stage's checks fail on what is there now
	//   stuck        trib can't get an answer, or can't land anything
	//   stopped      checks fail on a commit that passed before, so nothing lands
	//   taken-out    a commit broke a check, and trib took it out again
	//   handed-back  work that was handed over can't land
	//   leftovers    a check only passes with files that earlier runs left
	Kind     string        `json:"kind"`
	Stage    string        `json:"stage,omitempty"`
	Branch   string        `json:"branch,omitempty"` // the branch the work is on, if it is known
	Commit   string        `json:"commit,omitempty"` // what failed, or was taken out or handed back
	Title    string        `json:"title,omitempty"`
	Author   string        `json:"author,omitempty"`
	Since    *time.Time    `json:"since,omitempty"`
	Why      string        `json:"why"`
	Checks   []BrokenCheck `json:"checks,omitempty"`
	Output   string        `json:"output,omitempty"`   // the end of what the checks printed
	Suspects []Commit      `json:"suspects,omitempty"` // which commits it could be, newest first
	Culprit  string        `json:"culprit,omitempty"`  // the one that it is, once that is known
	Found    []string      `json:"found,omitempty"`    // what trib found out and did about it
	// Reproduce is shell commands that lead to the failure, in a clone. Where that takes
	// a branch, it is the one to mend it on.
	Reproduce []string `json:"reproduce,omitempty"`
	Next      string   `json:"next,omitempty"` // what to do once it is mended
}

type BrokenCheck struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Files   []string `json:"files,omitempty"` // all it sees, if it declares that
	Env     []string `json:"env,omitempty"`   // the variables it gets, besides the usual ones, if it declares those
}

const landIt = "Mend it there, then run trib commit and trib land."

// explanation gathers what is broken on a branch, going by a snapshot of it.
func (t *Trib) explanation(s *Snapshot) (*Explanation, error) {
	head := s.Commits[0].SHA
	e := &Explanation{Repo: s.Repo, Branch: s.Branch, Commit: head, Taken: s.Taken, Breaks: []Break{}}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	var gone []Break
	for _, st := range s.Stages {
		if st.Error != "" {
			e.Breaks = append(e.Breaks, Break{Kind: "stuck", Stage: st.Name, Commit: st.Target, Since: st.Updated, Why: st.Name + " can't be checked: " + st.Error})
		}
		if b, err := t.brokenStage(s, st, config); err != nil {
			return nil, err
		} else if b != nil {
			e.Breaks = append(e.Breaks, *b)
		}
		for _, o := range st.Outages {
			out, err := t.takenOut(s, st.Name, o, config)
			if err != nil {
				return nil, err
			}
			gone = append(gone, out...)
		}
		if c := st.Clean; c != nil && len(c.Failed) > 0 {
			e.Breaks = append(e.Breaks, Break{Kind: "leftovers", Stage: st.Name, Commit: c.Commit, Since: &c.Time, Why: c.String(),
				Checks: brokenChecks(config, c.Failed), Output: c.Log, Found: c.Broke,
				Reproduce: append([]string{"git worktree add --detach ../" + short(c.Commit) + " " + c.Commit, "cd ../" + short(c.Commit)}, commandsOf(config, c.Failed)...),
				Next:      "Mend it on a branch, then run trib commit -clean and trib land."})
		}
	}
	if q := s.Queue; q != nil {
		if q.Error != "" {
			e.Breaks = append(e.Breaks, Break{Kind: "stuck", Why: "nothing can land: " + q.Error})
		}
		if stop := q.Stopped; stop != nil {
			e.Breaks = append(e.Breaks, Break{Kind: "stopped", Commit: stop.Commit, Title: t.repo.title(stop.Commit), Since: &stop.Since,
				Why: stop.String(), Checks: brokenChecks(config, stop.Checks), Output: stop.Output,
				Found:     []string{"nothing lands or is taken out until that passes, and trib tries it again by itself"},
				Reproduce: append([]string{"git worktree add --detach ../" + short(stop.Commit) + " " + stop.Commit, "cd ../" + short(stop.Commit)}, commandsOf(config, stop.Checks)...),
				Next:      "Mend the machine or the service that the check needs. If it takes a change to the repository, land that: trib tries new work once while the line is stopped."})
		}
		for _, r := range q.Requests {
			if r.State == "returned" {
				e.Breaks = append(e.Breaks, t.handedBack(s.Branch, r, config))
			}
		}
	}
	e.Breaks = append(e.Breaks, gone...)
	urgent := []string{"stopped", "stuck", "broken", "taken-out", "handed-back", "leftovers"}
	slices.SortStableFunc(e.Breaks, func(a, b Break) int {
		return slices.Index(urgent, a.Kind) - slices.Index(urgent, b.Kind)
	})
	return e, nil
}

// brokenStage explains a stage whose checks fail, or returns nil if they don't.
func (t *Trib) brokenStage(s *Snapshot, st StageSnapshot, config *Config) (*Break, error) {
	if len(st.Outages) == 0 || st.Outages[0].Ended != nil {
		return nil, nil
	}
	o := st.Outages[0]
	b := &Break{Kind: "broken", Stage: st.Name, Commit: o.Latest, Since: &o.Began, Output: o.Output,
		Why: fmt.Sprintf("%s failed on %s", strings.Join(o.Checks, ", "), s.Branch), Checks: brokenChecks(config, o.Checks)}
	if b.Commit == "" {
		b.Commit = o.Commit
	}
	b.Title = t.repo.title(b.Commit)
	if st.State == "checking" {
		b.Found = append(b.Found, "checking "+short(st.Target)+" now")
	}
	if o.Why != "" {
		b.Found = append(b.Found, fmt.Sprintf("answered with a %s, because %s", o.Response, o.Why))
	}
	for _, q := range st.Searches {
		switch {
		case q.Answer == "":
			b.Found = append(b.Found, fmt.Sprintf("%s: finding what broke among %s", q.Check, commits(q.Among)))
		default:
			b.Found = append(b.Found, q.Check+": "+q.Answer)
		}
		if q.Culprit != "" {
			b.Culprit = q.Culprit
		}
		if q.Fix != "" {
			b.Found = append(b.Found, q.Check+": "+q.Fix)
		}
	}
	if st.Environment != nil {
		b.Why = fmt.Sprintf("%s failed in %s", strings.Join(o.Checks, ", "), st.Name)
		b.Reproduce = commandsOf(config, o.Checks)
		b.Next = "It checks what " + st.Name + " runs, so it passes once something that works runs there."
		return b, nil
	}
	b.Reproduce = append([]string{"git fetch origin", "git switch -c " + quote("mend-"+short(b.Commit)) + " " + quote(s.Branch)}, commandsOf(config, o.Checks)...)
	if s.Queue == nil {
		b.Reproduce = b.Reproduce[1:]
	}
	b.Next = landIt
	if st.Tagged == "" {
		return b, nil // nothing is known to have passed, so it could be any of them
	}
	pending, err := t.repo.count(st.Tagged, b.Commit)
	if err != nil {
		return nil, err
	}
	if pending > 0 {
		b.Suspects, err = t.repo.history(b.Commit, 0, min(pending, 200))
	}
	if len(b.Suspects) == 1 && len(st.Searches) == 0 && st.State == "failed" {
		b.Culprit = b.Commit // there is nothing to search
	}
	return b, err
}

// takenOut explains the commits that trib took out during an outage, unless someone
// brought them back since. After a day it stops reminding people.
func (t *Trib) takenOut(s *Snapshot, stage string, o Outage, config *Config) (found []Break, err error) {
	if o.Ended == nil || time.Since(*o.Ended) > showQuarantine {
		return nil, nil
	}
	add := func(commit, removed, why, bring string) error {
		if back, err := t.repo.brought(commit, removed, s.Branch); err != nil || back {
			return err
		}
		of, err := t.repo.history(commit, 0, 1)
		if err != nil {
			return err
		}
		found = append(found, Break{Kind: "taken-out", Stage: stage, Branch: of[0].Branch, Commit: commit, Title: of[0].Title, Author: of[0].Author,
			Since: &o.Began, Why: why, Checks: brokenChecks(config, o.Checks), Output: o.Output,
			Reproduce: append([]string{"git fetch origin", "git switch -c " + quote("mend-"+short(commit)) + " " + quote(s.Branch), bring}, commandsOf(config, o.Checks)...),
			Next:      landIt})
		return nil
	}
	if o.Reverted != "" && o.Culprit != "" {
		err := add(o.Culprit, o.Reverted, fmt.Sprintf("it broke %s, so trib reverted it in %s", strings.Join(o.Checks, ", "), short(o.Reverted)),
			"git revert --no-edit "+o.Reverted+"^2")
		if err != nil {
			return nil, err
		}
	}
	for _, commit := range o.Out {
		why := fmt.Sprintf("trib quarantined it in %s when %s broke, and kept it there", short(o.Quarantine), strings.Join(o.Checks, ", "))
		if s.Queue != nil && s.Queue.Quarantine != nil {
			for _, l := range s.Queue.Quarantine.Out {
				if l.Commit == commit {
					why += ": " + l.Why
				}
			}
		}
		pick, err := t.repo.pick(commit)
		if err != nil {
			return nil, err
		}
		if err := add(commit, o.Quarantine, why, pick); err != nil {
			return nil, err
		}
	}
	return found, nil
}

// pick returns the command that puts back a commit that was quarantined. It leaves a note
// of that in the message, for brought to find.
func (r Repo) pick(commit string) (string, error) {
	parents, err := r.git("log", "-1", "--format=%P", commit)
	if strings.Contains(parents, " ") {
		return "git cherry-pick -x -m 1 " + commit, err
	}
	return "git cherry-pick -x " + commit, err
}

// brought says whether a commit that was taken out is back, going by what git and trib
// write in the messages of commits that do that.
func (r Repo) brought(commit, removed, ref string) (bool, error) {
	patterns := []string{"--grep=^" + backTrailer + ": " + commit, "--grep=cherry picked from commit " + commit}
	if undone, err := r.commit(removed + "^2"); err == nil {
		patterns = append(patterns, "--grep=This reverts commit "+undone)
	}
	out, err := r.git(append(append([]string{"log", "--max-count=1", "--format=%H"}, patterns...), removed+".."+ref)...)
	return out != "", err
}

func (t *Trib) handedBack(onto string, r Request, config *Config) Break {
	// The work may have brought the check that it fails.
	if own, err := t.repo.config(r.SHA); err == nil {
		config = own
	}
	why := r.Why
	b := Break{Kind: "handed-back", Branch: r.Branch, Commit: r.SHA, Title: r.Title, Author: r.Author, Since: &r.Since, Why: why,
		Checks: brokenChecks(config, r.Checks), Output: r.Log, Next: landIt,
		Reproduce: append([]string{"git fetch origin", "git switch " + quote(r.Branch), "git merge " + quote(onto)}, commandsOf(config, r.Checks)...)}
	if strings.HasSuffix(why, restacking) {
		b.Next = "Restack or mend it there, then run trib commit and trib land."
	}
	return b
}

func brokenChecks(config *Config, names []string) (found []BrokenCheck) {
	for _, name := range names {
		if c, ok := config.Checks[name]; ok {
			found = append(found, BrokenCheck{name, c.Run, c.Files, c.Env})
		}
	}
	return found
}

func commandsOf(config *Config, names []string) (found []string) {
	for _, c := range brokenChecks(config, names) {
		found = append(found, strings.TrimSpace(c.Command))
	}
	return found
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./@%+=:,-]+$`)

// quote makes a name safe to paste into a shell. Branch names can hold nearly anything.
func quote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Explain prints what is broken, how to reproduce it and what to do then. If only isn't
// empty, it leaves out all that isn't about that commit, or work from that branch.
func (t *Trib) Explain(ctx context.Context, branch, only string, asJSON bool) error {
	s, err := t.Snapshot(ctx, branch)
	if err != nil {
		return err
	}
	e, err := t.explanation(s)
	if err != nil {
		return err
	}
	if only != "" {
		e.Breaks = slices.DeleteFunc(e.Breaks, func(b Break) bool {
			return b.Branch != only && (len(only) < 4 || !strings.HasPrefix(b.Commit, only) && !strings.HasPrefix(b.Culprit, only))
		})
	}
	if asJSON {
		enc := json.NewEncoder(t.out)
		enc.SetIndent("", "  ")
		return enc.Encode(e)
	}
	if len(e.Breaks) == 0 && only != "" {
		fmt.Fprintf(t.out, "nothing about %s is broken\n", only)
	} else if len(e.Breaks) == 0 {
		fmt.Fprintf(t.out, "nothing is broken on %s at %s\n", e.Branch, short(e.Commit))
	}
	for i, b := range e.Breaks {
		if i > 0 {
			fmt.Fprintln(t.out)
		}
		b.say(t.out)
	}
	return nil
}

func (b Break) say(out io.Writer) {
	what := map[string]string{"broken": "BROKEN", "stuck": "STUCK", "stopped": "STOPPED", "taken-out": "TAKEN OUT", "handed-back": "HANDED BACK", "leftovers": "LEFTOVERS"}[b.Kind]
	fmt.Fprintf(out, "%s: ", what)
	if b.Commit != "" && b.Title != "" {
		fmt.Fprintf(out, "%s %s", short(b.Commit), b.Title)
		if b.Author != "" {
			fmt.Fprintf(out, " (%s)", b.Author)
		}
		if b.Branch != "" {
			fmt.Fprintf(out, ", from %s", b.Branch)
		}
		fmt.Fprint(out, "\n  ")
	}
	fmt.Fprintln(out, b.Why)
	if b.Since != nil {
		fmt.Fprintf(out, "  since %s\n", b.Since.Local().Format("2006-01-02 15:04:05"))
	}
	for _, f := range b.Found {
		fmt.Fprintf(out, "  %s\n", f)
	}
	for _, c := range b.Checks {
		if len(c.Files) > 0 {
			fmt.Fprintf(out, "  %s sees only %s\n", c.Name, strings.Join(c.Files, " "))
		}
		if c.Env != nil {
			fmt.Fprintf(out, "  %s gets no variables but the usual ones and %q\n", c.Name, c.Env)
		}
	}
	section := func(title string, lines ...string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(out, "\n  %s:\n", title)
		for _, l := range lines {
			for line := range strings.Lines(l) {
				fmt.Fprintf(out, "    %s\n", strings.TrimRight(line, "\n"))
			}
		}
	}
	var suspects []string
	for _, c := range b.Suspects {
		suspects = append(suspects, fmt.Sprintf("%s %s (%s)", short(c.SHA), c.Title, c.Author))
	}
	section("it could be", suspects...)
	if o := strings.TrimSpace(b.Output); o != "" {
		section("output", o)
	}
	section("to reproduce it", b.Reproduce...)
	if b.Next != "" {
		fmt.Fprintf(out, "\n  %s\n", b.Next)
	}
}
