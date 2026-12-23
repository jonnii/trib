package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"
)

// Snapshot is everything there is to show about a branch and its stages. The
// terminal, the web page and agents all read the same one.
type Snapshot struct {
	Repo    string          `json:"repo"`
	Branch  string          `json:"branch"`
	Taken   time.Time       `json:"taken"`
	Commits []Commit        `json:"commits"` // newest first; a merged branch is one commit
	Stages  []StageSnapshot `json:"stages"`
	Queue   *Queue          `json:"queue,omitempty"` // work on its way here, if there is a remote
}

type Commit struct {
	SHA    string    `json:"sha"`
	Title  string    `json:"title"`
	Author string    `json:"author"`
	Time   time.Time `json:"time"`
}

// StageSnapshot is how far a stage has got and what is happening to the rest.
type StageSnapshot struct {
	Name string `json:"name"`
	// State is one of:
	//   passed    the newest commit is verified
	//   waiting   nothing is checking the commits past the tag yet
	//   checking  Target is being checked
	//   failed    Target failed, so the tag can't move until something newer passes
	//   stuck     Error says why the checks can't give an answer
	//   quiet     Target was being checked, but the reports stopped
	State    string         `json:"state"`
	Tagged   string         `json:"tagged,omitempty"` // the newest verified commit
	Behind   int            `json:"behind"`           // commits past it
	Since    *time.Time     `json:"since,omitempty"`  // when the oldest of those was committed
	Target   string         `json:"target,omitempty"` // the commit Checks is about
	Checks   []CheckStatus  `json:"checks"`
	Searches []SearchStatus `json:"searches,omitempty"`
	Error    string         `json:"error,omitempty"`
	Updated  *time.Time     `json:"updated,omitempty"` // when whatever is checking last reported
	Timings  []Timing       `json:"timings,omitempty"` // how long recent checks took, newest first
}

func (t *Trib) Snapshot(ctx context.Context, branch string) (*Snapshot, error) {
	ref, shared, err := t.sync(ctx, branch)
	if err != nil {
		return nil, err
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	s := &Snapshot{Repo: path.Base(t.repo.Dir), Branch: ref, Taken: time.Now()}
	if shared {
		if url, err := t.repo.git("remote", "get-url", remoteName); err == nil {
			s.Repo = strings.TrimSuffix(path.Base(url), ".git")
		}
		if s.Queue, err = t.queue(branch, head); err != nil {
			return nil, err
		}
	}
	furthest := 0
	for _, stage := range config.Stages {
		st, err := t.stageSnapshot(head, stage.Name)
		if err != nil {
			return nil, err
		}
		s.Stages = append(s.Stages, *st)
		furthest = max(furthest, st.Behind)
	}
	// Go a little past the last tag, but not through all of a long history.
	s.Commits, err = t.repo.history(head, 0, min(furthest+8, 100))
	return s, err
}

func (t *Trib) stageSnapshot(head, name string) (*StageSnapshot, error) {
	p, err := t.plan(head, name)
	if err != nil {
		return nil, err
	}
	s := &StageSnapshot{Name: name, State: "passed", Tagged: p.tagged, Behind: p.pending, Target: head, Checks: checkStatuses(p.checks)}
	rep, err := t.repo.report(name)
	if err != nil {
		return nil, err
	}
	s.Timings = stageTimings(p.stage, p.timings, rep.Timings)
	if p.pending == 0 {
		// The tag says these passed, even if no commit carries the evidence.
		for i := range s.Checks {
			s.Checks[i].State = "passed"
		}
		return s, nil
	}
	s.State = "waiting"
	if p.tagged != "" {
		oldest, err := t.repo.history(head, p.pending-1, 1)
		if err != nil {
			return nil, err
		}
		if len(oldest) == 1 {
			s.Since = &oldest[0].Time
		}
	}
	if rep.Target == "" {
		return s, nil
	}
	// The report may be about a commit that has since been verified, or that a
	// force push took off the branch.
	if ahead, err := t.repo.count(p.tagged, rep.Target); err != nil || ahead == 0 {
		return s, nil
	}
	if off, err := t.repo.count(head, rep.Target); err != nil || off > 0 {
		return s, nil
	}
	s.Target, s.Checks, s.Searches, s.Error, s.Updated = rep.Target, rep.Checks, rep.Searches, rep.Error, &rep.Updated
	switch {
	case rep.Error != "":
		s.State = "stuck"
	case rep.State == "failed":
		s.State = "failed"
	case time.Since(rep.Updated) > quietAfter:
		s.State = "quiet"
	default:
		s.State = "checking"
	}
	return s, nil
}

// history lists commits from a ref back, following first parents.
func (r Repo) history(ref string, skip, n int) ([]Commit, error) {
	out, err := r.git("log", "--first-parent", fmt.Sprint("--skip=", skip), fmt.Sprint("--max-count=", n),
		"-z", "--format=%H%n%P%n%an%n%cI%n%s%n%b", ref)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		f := strings.SplitN(entry, "\n", 6)
		if len(f) != 6 {
			return nil, fmt.Errorf("unexpected output from git log: %q", entry)
		}
		when, err := time.Parse(time.RFC3339, f[3])
		if err != nil {
			return nil, err
		}
		c := Commit{SHA: f[0], Author: f[2], Time: when, Title: f[4]}
		if strings.Contains(f[1], " ") {
			// A merge's subject only names a branch. GitHub puts what the
			// branch was for on the next line.
			if line, _, _ := strings.Cut(strings.TrimSpace(f[5]), "\n"); line != "" {
				c.Title = line
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// Status shows how far each stage has got and what the newest commit still needs.
func (t *Trib) Status(ctx context.Context, branch string) error {
	s, err := t.Snapshot(ctx, branch)
	if err != nil {
		return err
	}
	fmt.Fprintf(t.out, "%s is at %s %s\n", s.Branch, short(s.Commits[0].SHA), s.Commits[0].Title)
	for _, st := range s.Stages {
		switch {
		case st.Behind == 0:
			fmt.Fprintf(t.out, "\n%s: up to date, tag at %s\n", st.Name, short(st.Tagged))
			continue
		case st.Tagged == "":
			fmt.Fprintf(t.out, "\n%s: not verified yet\n", st.Name)
		default:
			fmt.Fprintf(t.out, "\n%s: tag at %s, %s behind\n", st.Name, short(st.Tagged), commits(st.Behind))
		}
		switch st.State {
		case "checking":
			fmt.Fprintf(t.out, "  checking %s now\n", short(st.Target))
		case "failed":
			fmt.Fprintf(t.out, "  %s failed\n", short(st.Target))
		case "stuck":
			fmt.Fprintf(t.out, "  can't check %s: %s\n", short(st.Target), st.Error)
		case "quiet":
			fmt.Fprintf(t.out, "  %s was being checked, but nothing has been heard since %s\n",
				short(st.Target), st.Updated.Local().Format(time.DateTime))
		}
		for _, c := range st.Checks {
			switch {
			case c.Evidence != "":
				fmt.Fprintf(t.out, "  proven   %-12s evidence in %s\n", c.Name, short(c.Evidence))
			case c.State == "waiting":
				fmt.Fprintf(t.out, "  missing  %s\n", c.Name)
			default:
				fmt.Fprintf(t.out, "  %-8s %s\n", c.State, c.Name)
			}
		}
		for _, search := range st.Searches {
			answer := search.Answer
			if answer == "" {
				answer = "finding what broke among " + commits(search.Among)
			}
			fmt.Fprintf(t.out, "  %s: %s\n", search.Check, answer)
		}
	}
	t.sayQueue(s.Queue)
	return nil
}

// StatusJSON is Status for programs.
func (t *Trib) StatusJSON(ctx context.Context, branch string) error {
	s, err := t.Snapshot(ctx, branch)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(t.out)
	enc.SetIndent("", "  ")
	return enc.Encode(s)
}
