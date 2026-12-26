package engine

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// revertTrailer is in each revert that trib makes and in the merge that lands it.
// It names the commit that was taken out, so that trib never does that twice.
const revertTrailer = "Trib-Reverts"

// revert takes a commit that broke a check back out of a branch.
type revert struct {
	culprit string
	commit  string // follows the culprit and undoes it, ready to be landed
	title   string
	landed  string // the merge that landed it, or empty
}

// undo makes the revert of a culprit, if that would get a check to pass on the
// commit that failed it. Otherwise it returns why not. Nothing is pushed yet.
func (t *Trib) undo(ctx context.Context, branch, target, culprit string, c plannedCheck) (r *revert, why string, err error) {
	// Going back and forth over the same change would never end.
	if of, err := t.repo.reverts(culprit); err != nil {
		return nil, "", err
	} else if of != "" {
		return nil, "it is itself a revert that trib made", nil
	}
	landed, err := t.repo.revertOf(culprit, remoteBranchRef(branch))
	if err != nil {
		return nil, "", err
	}
	if landed != "" {
		if here, err := t.repo.contains(target, landed); err != nil {
			return nil, "", err
		} else if here {
			return nil, fmt.Sprintf("%s did that already, and the check still fails", short(landed)), nil
		}
		return &revert{culprit: culprit, landed: landed}, "", nil
	}

	broke, err := t.repo.history(culprit, 0, 1)
	if err != nil {
		return nil, "", err
	}
	r = &revert{culprit: culprit, title: fmt.Sprintf("Revert %q", broke[0].Title)}
	message := fmt.Sprintf("%s\n\n%s broke %s on %s.\n\nTo bring it back, revert this commit on a branch off %s, fix it there and land that.\n\n%s: %s\n",
		r.title, short(culprit), c.name, branch, branch, revertTrailer, culprit)
	// It follows the culprit rather than the newest commit, so that merging it
	// takes out that one change and keeps what came later.
	before := culprit + "^1^{tree}"
	if r.commit, err = t.repo.commitTree(ctx, message, before, culprit); err != nil {
		return nil, "", err
	}
	tree, why, err := t.repo.merge(target, r.commit, branch)
	if err != nil || why != "" {
		return nil, why, err
	}
	candidate, err := t.repo.commitTree(ctx, "trib: "+r.title, tree, target, r.commit)
	if err != nil {
		return nil, "", err
	}
	in, err := t.input(c, candidate)
	if err != nil {
		return nil, "", err
	}
	job, err := t.job(ctx, c, candidate)
	if err != nil {
		return nil, "", err
	}
	res, err := t.runForgiving(ctx, t.backend, c, job, io.Discard)
	if err != nil {
		return nil, "", err
	}
	if !res.Passed {
		return nil, "the check fails without it too", nil
	}
	// With the evidence, landing it doesn't have to run the same check again.
	message += afterMuted(trailer(c.name, in.key(c), res.Run, res.on), res.Muted) + "\n"
	r.commit, err = t.repo.commitTree(ctx, message, before, culprit)
	return r, "", err
}

// commitTree makes a commit that no branch points to.
func (r Repo) commitTree(ctx context.Context, message, tree string, parents ...string) (string, error) {
	args := []string{"-c", "user.name=trib", "-c", "user.email=" + tribAddress, "-c", "commit.gpgSign=false", "commit-tree", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	return r.asTrib(ctx, message, args...)
}

// asTrib makes a commit with trib as the committer, which is how evidence knows it again. The
// environment goes before git's settings, so it could name somebody else.
func (r Repo) asTrib(ctx context.Context, message string, args ...string) (string, error) {
	return r.commands().RunEnv(ctx, []string{"GIT_COMMITTER_NAME=trib", "GIT_COMMITTER_EMAIL=" + tribAddress}, message, args...)
}

// reverts returns the commit that another one reverts, if trib made that one.
func (r Repo) reverts(commit string) (string, error) {
	return r.git("log", "-1", "--format=%(trailers:key="+revertTrailer+",valueonly,separator=%x2C)", commit)
}

// revertOf returns the merge that took a commit out of a branch again, if trib
// landed one.
func (r Repo) revertOf(commit, ref string) (string, error) {
	return r.git("log", "--first-parent", "--max-count=1", "--grep=^"+revertTrailer+": "+commit+"$", "--format=%H", commit+".."+ref)
}

// lost returns the merge that took a branch's own work out of ref again, if the
// branch doesn't have that merge yet. Git counts the work as merged, so landing the
// branch would leave it out. A branch that only started from there is fine.
func (r Repo) lost(head, ref string) (string, error) {
	if !r.mentions(ref, revertTrailer) {
		return "", nil
	}
	out, err := r.git("log", "--first-parent", "--grep=^"+revertTrailer+": ",
		"--format=%H %(trailers:key="+revertTrailer+",valueonly,separator=%x2C)", head+".."+ref)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		merge, culprit, _ := strings.Cut(strings.TrimSpace(line), " ")
		if started, err := r.contains(head, culprit); err != nil {
			return "", err
		} else if started {
			continue
		}
		parents, err := r.git("log", "-1", "--format=%P", culprit)
		if err != nil {
			return "", err
		}
		// The last parent is the work that landed.
		if p := strings.Fields(parents); len(p) > 1 {
			if ours, err := r.contains(head, p[len(p)-1]); err != nil || ours {
				return merge, err
			}
		}
	}
	return "", nil
}

// revert lands the reverts that are ready, ahead of any other work, since that
// can't land while the branch is broken. It reports whether it dealt with any.
func (l *lander) revert(ctx context.Context, ref, head string) (busy bool, err error) {
	if !l.reverts {
		return false, nil
	}
	var from []*Trib
	// If something newer has arrived, that may be the fix, so check it first.
	if p, err := l.plan(ref, l.stage); err == nil && p.target != "" && p.target == l.retry.commit {
		from = append(from, l.Trib)
	}
	// Later stages are too slow to wait for in the same way.
	for _, f := range l.later.all() {
		from = append(from, f.Trib)
	}
	for _, t := range from {
		s := t.searches.ready()
		if s == nil {
			continue
		}
		r := *s.revert
		var why string
		// Another check may have led to the same commit.
		if r.landed, err = l.repo.revertOf(r.culprit, ref); err != nil {
			return false, err
		}
		if r.landed == "" {
			fmt.Fprintf(l.out, "reverting %s, which broke %s\n", short(r.culprit), s.check)
			a, err := l.land(ctx, head, []Request{{SHA: r.commit, Branch: "revert-" + short(r.culprit), Title: r.title, Time: s.found, reverts: r.culprit}})
			if err != nil {
				return false, err
			}
			if a.stopped != nil {
				l.halt(a.stopped)
				return false, nil // the revert is still ready
			}
			if why = a.why; len(a.conflicts) > 0 {
				why = a.conflicts[0].Why
			}
			if r.landed, err = l.repo.revertOf(r.culprit, ref); err != nil {
				return false, err
			}
			if r.landed == "" && why == "" {
				return true, nil // the branch moved, so look at it again first
			}
		}
		t.reverted(s, r.landed, why)
		return true, nil
	}
	return false, nil
}

// ready returns a search whose revert hasn't landed yet, if there is one.
func (s *searches) ready() *search {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, one := range s.running {
		if one.revert != nil && one.revert.landed == "" {
			return one
		}
	}
	return nil
}

// reverted records how landing a revert went. It is tried only once.
func (t *Trib) reverted(s *search, landed, why string) {
	t.searches.mu.Lock()
	defer t.searches.mu.Unlock()
	if why != "" {
		s.revert = nil
		fmt.Fprintf(t.out, "  %s: not reverted, because %s\n", s.check, why)
	} else {
		s.revert.landed = landed
	}
	if t.searches.running[s.asks] == s {
		t.live.fix(s.asks, s.revert, why)
	}
}

// knownBroken says whether a commit is known to fail all of these checks.
func (t *Trib) knownBroken(commit string, checks []plannedCheck) bool {
	t.searches.mu.Lock()
	defer t.searches.mu.Unlock()
	return commit == t.retry.commit && !slices.ContainsFunc(checks, func(c plannedCheck) bool { return !t.searches.failing[c.Asks()] })
}

// Outage is a time during which a stage's checks failed.
type Outage struct {
	Commit   string     `json:"commit"` // the first one that failed
	Checks   []string   `json:"checks"`
	Began    time.Time  `json:"began"`              // when that was noticed
	Ended    *time.Time `json:"ended,omitempty"`    // empty while it lasts
	Fixed    string     `json:"fixed,omitempty"`    // the commit that passed
	Culprit  string     `json:"culprit,omitempty"`  // the last one found
	Reverted string     `json:"reverted,omitempty"` // the merge that took the culprit out, if trib did
	// Latest is the last commit that failed, and Output the end of what its checks
	// printed. Only the newest few outages have that.
	Latest string `json:"latest,omitempty"`
	Output string `json:"output,omitempty"`
	// Tests are those that failed on Latest, by check, as far as reports say.
	Tests failedTests `json:"tests,omitempty"`
	// Response is the last thing trib did about it, if anything: retest, revert,
	// quarantine or stop. Why is what it went by.
	Response string `json:"response,omitempty"`
	Why      string `json:"why,omitempty"`
	// The rest is about a quarantine.
	Quarantine string   `json:"quarantine,omitempty"` // the commit that quarantined others
	Among      int      `json:"among,omitempty"`      // how many it quarantined
	Back       string   `json:"back,omitempty"`       // the merge that put the good ones back
	Out        []string `json:"out,omitempty"`        // those that stay there
}

func (o Outage) lasted() time.Duration {
	if o.Ended == nil {
		return time.Since(o.Began)
	}
	return o.Ended.Sub(o.Began)
}

// DurationText reports elapsed time at the same precision as check timings.
func (o Outage) DurationText() string { return seconds(o.lasted().Seconds()) }

// Resolution says what ended the outage.
func (o Outage) Resolution() string {
	switch {
	case o.Ended == nil:
		return "still broken"
	case o.Quarantine != "":
		return o.quarantined()
	case o.Reverted != "":
		return "trib reverted " + short(o.Culprit)
	case o.Fixed == o.Commit:
		return "passed when tried again"
	}
	return "fixed by " + short(o.Fixed)
}

func (o Outage) quarantined() string {
	how := "trib quarantined " + commits(o.Among)
	if o.Back != "" {
		how += fmt.Sprintf(" and put %d back", o.Among-len(o.Out))
	}
	if len(o.Out) > 0 {
		var out []string
		for _, commit := range o.Out {
			out = append(out, short(commit))
		}
		how += ", kept " + strings.Join(out, ", ")
	}
	return how
}

func (r *Report) outage() *Outage {
	if len(r.Outages) == 0 || r.Outages[0].Ended != nil {
		return nil
	}
	return &r.Outages[0]
}

// keepOutputs is how many outages keep their output, for whoever mends what was taken
// out. All of it goes along with every report.
const keepOutputs = 5

// broke records that a commit failed. It may not be the first to.
func (r *reporter) broke(commit string, checks []plannedCheck, output string) {
	r.update(func(rep *Report) {
		o := rep.outage()
		if o == nil {
			rep.Outages = append([]Outage{{Commit: commit, Began: time.Now()}}, rep.Outages...)
			rep.Outages = rep.Outages[:min(len(rep.Outages), keepTimings)]
			o = &rep.Outages[0]
		}
		o.Latest, o.Output, o.Tests = commit, tail(output), testsOf(checks)
		for i := keepOutputs; i < len(rep.Outages); i++ {
			rep.Outages[i].Output = ""
		}
		for _, c := range checks {
			if !slices.Contains(o.Checks, c.name) {
				o.Checks = append(o.Checks, c.name)
			}
		}
	})
}

// mended records that a commit passed, if what came before it was broken.
func (r *reporter) mended(commit string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	broken := r.report.outage() != nil
	r.mu.Unlock()
	if !broken {
		return
	}
	r.update(func(rep *Report) {
		if o := rep.outage(); o != nil {
			now := time.Now()
			o.Ended, o.Fixed = &now, commit
		}
	})
}

// blamed records what broke a stage.
func (r *reporter) blamed(culprit string) {
	r.update(func(rep *Report) {
		if o := rep.outage(); o != nil {
			o.Culprit = culprit
		}
	})
}

// fix says what became of the revert of a check's culprit.
func (r *reporter) fix(asks string, v *revert, why string) {
	r.update(func(rep *Report) {
		i := slices.IndexFunc(rep.Searches, func(s SearchStatus) bool { return s.Command == asks })
		if i < 0 {
			return
		}
		s := &rep.Searches[i]
		switch {
		case why != "":
			s.Fix = "not reverted, because " + why
		case v == nil:
			s.Fix = "trying without it"
		case v.landed == "":
			s.Fix = "reverting it"
		default:
			s.Fix = "reverted in " + short(v.landed)
			if o := rep.outage(); o != nil {
				o.Culprit, o.Reverted = v.culprit, v.landed
			}
		}
	})
}
