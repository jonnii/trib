package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	// Skipped has the settings in trib.yaml that trib watch is too old for and goes
	// without. Whoever reads this can have a newer version that knows them.
	Skipped []string `json:"skipped,omitempty"`
}

type Commit struct {
	SHA    string    `json:"sha"`
	Title  string    `json:"title"`
	Author string    `json:"author"`
	Time   time.Time `json:"time"`
	// These say how it got here, if trib landed it.
	Branch   string  `json:"branch,omitempty"`
	Waited   float64 `json:"waited,omitempty"`   // seconds since it was handed over
	Together int     `json:"together,omitempty"` // how much landed on the same checks, this included
	// These name the commits that this one deals with, if trib made it to do that.
	Quarantined []string `json:"quarantined,omitempty"` // it quarantined these
	Back        []string `json:"back,omitempty"`        // it put these back
	Reverts     string   `json:"reverts,omitempty"`     // it took this one out
	Hotfixes    []string `json:"hotfixes,omitempty"`    // it has these in some form, which an environment got first
}

// StageSnapshot is how far a stage has got and what is happening to the rest.
type StageSnapshot struct {
	Name string `json:"name"`
	// State is one of:
	//   passed    the newest commit that reached this stage is verified
	//   waiting   nothing is checking what is past the tag yet, or Waiting says
	//             why there is nothing to check
	//   checking  Target is being checked
	//   failed    Target failed, so the tag can't move until something newer passes
	//   stuck     Error says why the checks can't give an answer
	//   quiet     Target was being checked, but the reports stopped
	State    string         `json:"state"`
	Tagged   string         `json:"tagged,omitempty"` // the newest verified commit
	Behind   int            `json:"behind"`           // commits on the branch past it
	Since    *time.Time     `json:"since,omitempty"`  // when the oldest of those was committed
	Target   string         `json:"target,omitempty"` // the commit Checks is about
	Checks   []CheckStatus  `json:"checks"`
	Searches []SearchStatus `json:"searches,omitempty"`
	Error    string         `json:"error,omitempty"`
	Updated  *time.Time     `json:"updated,omitempty"` // when whatever is checking last reported
	Timings  []Timing       `json:"timings,omitempty"` // how long recent checks took, newest first
	Outages  []Outage       `json:"outages,omitempty"` // when its checks were failing, newest first
	Waiting  string         `json:"waiting,omitempty"`
	Clean    *CleanCheck    `json:"clean,omitempty"` // the last time a verified commit was checked from nothing
	Short    []string       `json:"short,omitempty"` // checks that need files that they don't declare
	// Environment is where the stage's commits run, if its checks need them running.
	Environment *EnvironmentSnapshot `json:"environment,omitempty"`
}

// EnvironmentSnapshot is what an environment runs and what could replace it.
type EnvironmentSnapshot struct {
	Running string `json:"running,omitempty"` // the commit it last said it runs
	Behind  int    `json:"behind"`            // commits on the branch past that one
	After   string `json:"after"`             // the stage that commits pass before they come here
	Ready   string `json:"ready,omitempty"`   // the newest commit that passed it, if that is newer
	Newer   int    `json:"newer,omitempty"`   // how many commits newer
	// Same is the newest commit that needn't be put here, because all since Running only
	// changed ignored files. It is empty if there is none.
	Same string `json:"same,omitempty"`
	// Deploys says that trib can put a commit here, if somebody promotes it.
	Deploys bool `json:"deploys,omitempty"`
	// Promotions are the ones that trib carried out or refused, newest first.
	Promotions []Promotion `json:"promotions,omitempty"`
	// Hotfix has what it runs, or is about to, that didn't come from the branch.
	Hotfix *HotfixLine `json:"hotfix,omitempty"`
	// Strays are the services that run something that nobody promoted.
	Strays []Stray `json:"strays,omitempty"`
}

func (t *Trib) Snapshot(ctx context.Context, branch string) (*Snapshot, error) {
	ref, shared, err := t.sync(ctx, branch)
	if err != nil {
		return nil, err
	}
	return t.snapshot(branch, ref, shared)
}

// snapshot is Snapshot without asking the remote for news.
func (t *Trib) snapshot(branch, ref string, shared bool) (*Snapshot, error) {
	// Share one ref walk between the queue, evidence and all stages. Use
	// a private reader so a concurrent fetch or landing never sees this view.
	if all, ok := t.repo.refs(); ok {
		repo := t.repo
		repo.view = &all
		t = &Trib{repo: repo, inputs: t.inputs, live: t.live, local: t.local}
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	s := &Snapshot{Repo: path.Base(t.repo.Dir), Branch: branch, Taken: time.Now()}
	var lines map[string]*HotfixLine
	if shared {
		s.Branch = remoteName + "/" + branch
		if url, err := t.repo.git("remote", "get-url", remoteName); err == nil {
			s.Repo = strings.TrimSuffix(path.Base(url), ".git")
		}
		if s.Queue, err = t.queue(branch, head); err != nil {
			return nil, err
		}
		if lines, err = t.hotfixLines(ref, config, s.Queue); err != nil {
			return nil, err
		}
		if err := t.extents(head, config, s.Queue); err != nil {
			return nil, err
		}
	}
	rep, err := t.repo.report(config.Stages[0].Name)
	if err != nil {
		return nil, err
	}
	s.Skipped = rep.Skipped
	furthest := 0
	for _, stage := range config.Stages {
		st, err := t.stageSnapshot(head, config, stage)
		if err != nil {
			return nil, err
		}
		if st.Environment != nil {
			st.Environment.Hotfix = lines[stage.Name]
		}
		s.Stages = append(s.Stages, *st)
		furthest = max(furthest, st.Behind)
		if st.Environment != nil {
			furthest = max(furthest, st.Environment.Behind)
		}
	}
	// Go past the last tag and through recent events, but not all of a long history.
	s.Commits, err = t.repo.history(head, 0, min(max(furthest+8, 60), 200))
	return s, err
}

func (t *Trib) environmentSnapshot(head string, config *Config, stage Stage) (*EnvironmentSnapshot, error) {
	before, _ := config.Before(stage)
	e := &EnvironmentSnapshot{After: before.Name, Deploys: stage.Deploy != ""}
	rep, err := t.repo.promotions(stage.Name)
	if err != nil {
		return nil, err
	}
	e.Promotions, e.Strays = rep.Past, rep.Strays
	if _, e.Running, err = t.repo.tag(stage.EnvironmentTag()); err != nil {
		return nil, err
	}
	if e.Behind, err = t.repo.count(e.Running, head); err != nil {
		return nil, err
	}
	_, passed, err := t.repo.tag(before.Tag())
	if err != nil || passed == "" {
		return e, err
	}
	newer, err := t.repo.count(e.Running, passed)
	if err != nil || newer == 0 {
		return e, err
	}
	if e.Running != "" {
		same, err := t.sameAs(config, e.Running, passed)
		if err != nil {
			return nil, err
		}
		if same != e.Running {
			e.Same = same
		}
	}
	if e.Same != passed {
		e.Ready, e.Newer = passed, newer
	}
	return e, nil
}

func (t *Trib) stageSnapshot(head string, config *Config, stage Stage) (*StageSnapshot, error) {
	p, err := t.plan(head, stage.Name)
	if err != nil {
		return nil, err
	}
	s := &StageSnapshot{Name: stage.Name, State: "passed", Tagged: p.tagged, Target: p.target, Waiting: p.waiting, Checks: checkStatuses(p.checks)}
	if s.Behind, err = t.repo.count(p.tagged, head); err != nil {
		return nil, err
	}
	if stage.Environment != "" {
		if s.Environment, err = t.environmentSnapshot(head, config, stage); err != nil {
			return nil, err
		}
	}
	rep, err := t.repo.report(stage.Name)
	if err != nil {
		return nil, err
	}
	s.Outages = rep.Outages
	if p.waiting == "" && p.pending == 0 && rep.outage() != nil {
		s.Outages = s.Outages[1:] // it is over, but whoever reported it hasn't noticed
	}
	s.Timings, s.Clean = stageTimings(p.stage, p.timings, rep.Timings), rep.Clean
	for _, c := range p.checks {
		if asked, ok := rep.Short[c.name]; ok && asked == c.Asks() {
			s.Short = append(s.Short, c.name)
		}
	}
	if stage.Environment != "" && rep.Error != "" {
		// Without an answer, not even the tags are sure to be right.
		s.State, s.Error, s.Updated = "stuck", rep.Error, &rep.Updated
		s.Checks = []CheckStatus{}
		return s, nil
	}
	if p.waiting != "" {
		s.State = "waiting"
		return s, nil
	}
	if p.pending == 0 {
		// The tag says these passed, even if no commit carries the evidence.
		for i := range s.Checks {
			s.Checks[i].State = "passed"
		}
		return s, nil
	}
	s.State = "waiting"
	if p.tagged != "" {
		oldest, err := t.repo.history(p.target, p.pending-1, 1)
		if err != nil {
			return nil, err
		}
		if len(oldest) == 1 {
			s.Since = &oldest[0].Time
		}
	}
	if rep.Target == "" || stage.Environment != "" && rep.Target != p.target {
		return s, nil
	}
	// The report may be about a commit that has since been verified, or that a
	// force push took off the branch.
	if ahead, err := t.repo.count(p.tagged, rep.Target); err != nil || ahead == 0 && !p.rollback {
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

// trailers is the part of a git log format that gives a trailer's values on one line.
func trailers(key string) string {
	return "%(trailers:key=" + key + ",valueonly,separator=%x20)"
}

// history lists commits from a ref back, following first parents.
func (r Repo) history(ref string, skip, n int) ([]Commit, error) {
	out, err := r.git("log", "--first-parent", fmt.Sprint("--skip=", skip), fmt.Sprint("--max-count=", n),
		"-z", "--format=%H%n%P%n%an%n%cI%n"+trailers(landedTrailer)+"%n"+trailers(quarantineTrailer)+"%n"+
			trailers(backTrailer)+"%n"+trailers(revertTrailer)+"%n"+trailers(hotfixTrailer)+"%n%s%n%b", ref)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		f := strings.SplitN(entry, "\n", 11)
		if len(f) != 11 {
			return nil, fmt.Errorf("unexpected output from git log: %q", entry)
		}
		when, err := time.Parse(time.RFC3339, f[3])
		if err != nil {
			return nil, err
		}
		c := Commit{SHA: f[0], Author: f[2], Time: when, Title: f[9],
			Quarantined: strings.Fields(f[5]), Back: strings.Fields(f[6]), Reverts: f[7], Hotfixes: words(f[8:9])}
		if f[4] != "" {
			l := Landing{Together: 1}
			l.read(f[4])
			c.Branch, c.Waited, c.Together = l.Branch, l.Waited, l.Together
		}
		if strings.Contains(f[1], " ") {
			// A merge's subject only names a branch. GitHub puts what the
			// branch was for on the next line.
			if line, _, _ := strings.Cut(strings.TrimSpace(f[10]), "\n"); line != "" {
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
	if len(s.Skipped) > 0 {
		fmt.Fprintln(t.out, saySkipped("trib watch", s.Skipped))
	}
	for _, st := range s.Stages {
		e := st.Environment
		if e != nil {
			fmt.Fprintf(t.out, "\n%s: ", st.Name)
			e.say(t.out, st)
		}
		switch {
		case e != nil && st.State == "passed":
			continue
		case e != nil:
		case st.Behind == 0:
			fmt.Fprintf(t.out, "\n%s: up to date, tag at %s\n", st.Name, short(st.Tagged))
			if len(st.Outages) > 0 {
				o := st.Outages[0]
				fmt.Fprintf(t.out, "  last broken for %s from %s, %s\n",
					seconds(o.lasted().Seconds()), o.Began.Local().Format("2006-01-02 15:04"), o.how())
			}
			st.sayClean(t.out)
			continue
		case st.Tagged == "":
			fmt.Fprintf(t.out, "\n%s: not verified yet\n", st.Name)
		default:
			fmt.Fprintf(t.out, "\n%s: tag at %s, %s behind\n", st.Name, short(st.Tagged), commits(st.Behind))
		}
		st.sayClean(t.out)
		if st.State == "passed" {
			continue // everything that got this far
		}
		if st.Waiting != "" {
			fmt.Fprintf(t.out, "  waiting, because %s\n", st.Waiting)
		}
		switch st.State {
		case "checking":
			fmt.Fprintf(t.out, "  checking %s now\n", short(st.Target))
		case "failed":
			fmt.Fprintf(t.out, "  %s failed; trib explain has the output and how to reproduce it\n", short(st.Target))
			if len(st.Outages) > 0 && st.Outages[0].Ended == nil {
				fmt.Fprintf(t.out, "  broken for %s\n", seconds(st.Outages[0].lasted().Seconds()))
			}
		case "stuck":
			fmt.Fprintf(t.out, "  can't check %s: %s\n", cmp.Or(short(st.Target), "it"), st.Error)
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
			if search.Fix != "" {
				fmt.Fprintf(t.out, "  %s: %s\n", search.Check, search.Fix)
			}
		}
	}
	t.sayQueue(s.Queue)
	return nil
}

func (s StageSnapshot) sayClean(out io.Writer) {
	if s.Clean != nil {
		fmt.Fprintf(out, "  %s (%s)\n", s.Clean, s.Clean.Time.Local().Format(time.DateTime))
		for _, line := range s.Clean.Broke {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
	for _, name := range s.Short {
		fmt.Fprintf(out, "  %s\n", sayShort(name))
	}
}

// say prints what an environment runs, and what is ready to replace it.
func (e *EnvironmentSnapshot) say(out io.Writer, s StageSnapshot) {
	switch {
	case e.Running == "":
		fmt.Fprint(out, "not known to be running anything")
	case s.State == "passed":
		fmt.Fprintf(out, "running %s, which passed", short(e.Running))
	default:
		fmt.Fprintf(out, "running %s", short(e.Running))
	}
	fmt.Fprintln(out)
	if e.Same != "" {
		fmt.Fprintf(out, "  %s needn't go there, since it only changes files that never need a build\n", short(e.Same))
	}
	if e.Hotfix != nil {
		e.Hotfix.say(out, s.Name)
	}
	if e.Ready != "" && e.Running != "" {
		fmt.Fprintf(out, "  %s passed %s and is %s newer\n", short(e.Ready), e.After, commits(e.Newer))
		if e.Deploys {
			fmt.Fprintf(out, "  see what that would change with trib promote %s\n", s.Name)
		}
	}
	if len(e.Promotions) > 0 {
		if p := e.Promotions[0]; p.Ended == nil || p.State != "done" && time.Since(*p.Ended) < 24*time.Hour {
			fmt.Fprintf(out, "  %s\n", p)
		}
	}
	for _, stray := range e.Strays {
		fmt.Fprintf(out, "  %s\n", stray)
	}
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
