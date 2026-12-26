package engine

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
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
	// TestBook changes whenever there is news about single tests. It is empty if none are known.
	TestBook string `json:"test_book,omitempty"`
	// Status fills in Dials to show whether work goes through as it should.
	Dials []Dial `json:"dials,omitempty"`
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
	Run      string  `json:"run,omitempty"`      // the landing run that they were in, unless an older trib landed it
	// These name the commits that this one deals with, if trib made it to do that.
	Quarantined []string `json:"quarantined,omitempty"` // it quarantined these
	Back        []string `json:"back,omitempty"`        // it put these back
	Reverts     string   `json:"reverts,omitempty"`     // it took this one out
	Hotfixes    []string `json:"hotfixes,omitempty"`    // it has these in some form, which an environment got first
	Makers

	parent string // the one before it on the branch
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
	State    StageState     `json:"state"`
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
	Flaky    []Flake        `json:"flaky,omitempty"` // checks that failed and then passed on the same files, newest first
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
	Refused string `json:"refused,omitempty"` // why Ready can't come here, if it can't
	// Hooks are about Ready, not the checks of what runs here.
	Hooks []PromotionHook `json:"hooks,omitempty"`
	// Same is the newest commit that needn't be put here, because all since Running only
	// changed ignored files. It is empty if there is none.
	Same string `json:"same,omitempty"`
	// Deploys says that trib can put a commit here, if somebody promotes it.
	Deploys bool `json:"deploys,omitempty"`
	// Promotions are the last ones that trib carried out or refused, newest first.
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
		t = t.snapshotReader()
		t.repo.view = &all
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
	if s.TestBook, err = t.repo.ref(protocol.TestsOf(branch)); err != nil {
		return nil, err
	}
	mutes, err := t.repo.ref(protocol.Branches + protocol.MuteBranch(branch))
	if err != nil {
		return nil, err
	}
	if t.mutes.of(branch); mutes != "" {
		s.TestBook += "+" + mutes
	}
	var lines map[string]*HotfixLine
	if shared {
		s.Branch = remoteName + "/" + branch
		if url, err := t.repo.git("remote", "get-url", remoteName); err == nil {
			s.Repo = strings.TrimSuffix(path.Base(url), ".git")
		}
		if s.Queue, err = t.repo.queue(branch, head); err != nil {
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

// recentPromotions is how many a snapshot has. Releases has the rest.
const recentPromotions = 50

func (t *Trib) environmentSnapshot(head string, config *Config, stage Stage) (*EnvironmentSnapshot, error) {
	before, _ := config.Before(stage)
	e := &EnvironmentSnapshot{After: before.Name, Deploys: stage.Deploy != ""}
	rep, err := t.repo.promotions(stage.Name)
	if err != nil {
		return nil, err
	}
	e.Promotions, e.Strays = rep.Past[:min(len(rep.Past), recentPromotions)], rep.Strays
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
		// The current tag is authoritative. No older passes are needed here.
		decision, err := t.checkPromotion(head, stage.Name, e.Running, passed, stagePasses{stage: before.Name, latest: passed})
		if err != nil {
			return nil, err
		}
		e.Refused = decision.refused
		if e.Refused == "" && stage.Promotion != nil {
			review, err := t.repo.reviewPromotion(head, rep, e.Running, passed)
			if err != nil {
				return nil, err
			}
			e.Hooks = review.Hooks
			e.Refused, _ = review.block(stage)
		}
	}
	return e, nil
}

func (t *Trib) stageSnapshot(head string, config *Config, stage Stage) (*StageSnapshot, error) {
	p, err := t.plan(head, stage.Name)
	if err != nil {
		return nil, err
	}
	s := &StageSnapshot{Name: stage.Name, State: StageStatePassed, Tagged: p.tagged, Target: p.target, Waiting: p.waiting, Checks: checkStatuses(p.checks)}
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
	if s.Flaky, err = t.flakes(head, stage, rep.Flaky); err != nil {
		return nil, err
	}
	for _, c := range p.checks {
		if asked, ok := rep.Short[c.name]; ok && asked == c.Asks() {
			s.Short = append(s.Short, c.name)
		}
	}
	if stage.Environment != "" && rep.Error != "" {
		// Without an answer, not even the tags are sure to be right.
		s.State, s.Error, s.Updated = StageStateStuck, rep.Error, &rep.Updated
		s.Checks = []CheckStatus{}
		return s, nil
	}
	if p.waiting != "" {
		s.State = StageStateWaiting
		if p.landing != "" && rep.State == "failed" && rep.Target == p.landing {
			s.State, s.Target, s.Checks, s.Updated = StageStateFailed, rep.Target, rep.Checks, &rep.Updated
		}
		return s, nil
	}
	if p.pending == 0 {
		// The tag says these passed, even if no commit carries the evidence.
		for i := range s.Checks {
			s.Checks[i].State = "passed"
		}
		return s, nil
	}
	s.State = StageStateWaiting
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
		s.State = StageStateStuck
	case rep.State == "failed":
		s.State = StageStateFailed
	case time.Since(rep.Updated) > quietAfter:
		s.State = StageStateQuiet
	default:
		s.State = StageStateChecking
	}
	return s, nil
}

// trailers is the part of a git log format that gives a trailer's values on one line.
func trailers(key string) string {
	return "%(trailers:key=" + key + ",valueonly,separator=%x20)"
}

// eachTrailer is the same for one whose values can have spaces in them.
func eachTrailer(key string) string {
	return "%(trailers:key=" + key + ",valueonly,unfold,separator=%x01)"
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
			Quarantined: strings.Fields(f[5]), Back: strings.Fields(f[6]), Reverts: f[7], Hotfixes: words(f[8:9]),
			Makers: readMakers(said(f[10], agentTrailer), said(f[10], personTrailer)).or(f[2])}
		c.parent, _, _ = strings.Cut(f[1], " ")
		if f[4] != "" {
			l := Landing{Together: 1}
			l.read(f[4])
			c.Branch, c.Waited, c.Together, c.Run = l.Branch, l.Waited, l.Together, l.Run
		}
		if strings.Contains(f[1], " ") {
			// GitHub and earlier TRIB merges name the branch in the subject
			// and put the change title in the body.
			if line, _, _ := strings.Cut(strings.TrimSpace(f[10]), "\n"); line != "" {
				c.Title = line
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}
