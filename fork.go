package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// When a branch is broken and work is waiting to land on it, trib can carry on from
// the last verified commit instead. It adds a commit that brings those files back, so
// nothing is rewritten and everyone's work still merges. Then it finds out on the
// side which of the commits it set aside are to blame, and puts the others back.
const (
	// asideTrailer is in the commit that sets others aside, once for each of them.
	asideTrailer = "Trib-Set-Aside"
	// backTrailer is in the merge that puts them back, once for each of them.
	backTrailer = "Trib-Put-Back"
)

// maxAside is the most commits that trib sets aside. If more are unverified, the tag
// is so far behind that going back to it would surprise people.
const maxAside = 32

// showFork is how long people are reminded of what was left out.
const showFork = 24 * time.Hour

// Fork is a time when a branch went on without some of its commits.
type Fork struct {
	Commit   string     `json:"commit"`          // what set them aside
	Base     string     `json:"base,omitempty"`  // the verified commit whose files it brought back
	Suspects []string   `json:"suspects"`        // oldest first
	Out      []LeftOut  `json:"out,omitempty"`   // those that won't be put back
	Back     string     `json:"back,omitempty"`  // the merge that put the others back
	Tries    int        `json:"tries,omitempty"` // how often putting them back didn't work
	Ended    *time.Time `json:"ended,omitempty"` // empty while trib still has to decide about some
}

// LeftOut is a commit that somebody has to fix before it can come back.
type LeftOut struct {
	Commit string `json:"commit"`
	Title  string `json:"title"`
	Why    string `json:"why"`
}

func (f *Fork) open() bool { return f != nil && f.Ended == nil }

// undecided returns the commits that are set aside and may be put back.
func (f *Fork) undecided() []string {
	return slices.DeleteFunc(slices.Clone(f.Suspects), f.leftOut)
}

func (f *Fork) leftOut(commit string) bool {
	return slices.ContainsFunc(f.Out, func(o LeftOut) bool { return o.Commit == commit })
}

func (f *Fork) String() string {
	if f.open() {
		return fmt.Sprintf("%s set aside in %s, finding out which to put back", commits(len(f.undecided())), short(f.Commit))
	}
	var out []string
	for _, o := range f.Out {
		out = append(out, short(o.Commit))
	}
	back := len(f.undecided())
	switch {
	case len(out) == 0:
		return fmt.Sprintf("%s set aside in %s and put back", commits(back), short(f.Commit))
	case back == 0:
		return fmt.Sprintf("%s set aside in %s and left out", strings.Join(out, ", "), short(f.Commit))
	}
	return fmt.Sprintf("%s set aside in %s, %d put back, left out %s", commits(len(f.Suspects)), short(f.Commit), back, strings.Join(out, ", "))
}

// triage is the search for the commits that can be put back.
type triage struct {
	done chan struct{} // closed once the rest is there
	back *Request      // puts back those that pass together, if there are any
	out  []LeftOut
	err  error
}

// unverified returns the last commit known to pass the stage that work has to pass to
// land, and what came after it, oldest first. There is nothing if trib shouldn't go
// back there.
func (l *lander) unverified(head string) (base string, suspects []string, err error) {
	config, err := l.repo.config(head)
	if err != nil {
		return "", nil, err
	}
	stage, err := config.stage(l.stage)
	if err != nil {
		return "", nil, err
	}
	if slices.ContainsFunc(stage.Checks, l.live.distrusts) {
		return "", nil, nil // the last commit to pass may be broken too
	}
	if _, base, err = l.repo.tag(stage.Tag()); err != nil || base == "" {
		return "", nil, err
	}
	if on, err := l.repo.contains(head, base); err != nil || !on {
		return "", nil, err
	}
	out, err := l.repo.git("log", "--first-parent", "--reverse",
		"--format=%H %(trailers:key="+asideTrailer+",valueonly,separator=%x2C)", base+".."+head)
	if err != nil {
		return "", nil, err
	}
	tagged := base
	for line := range strings.Lines(out) {
		commit, aside, _ := strings.Cut(strings.TrimSpace(line), " ")
		if len(suspects) == 0 {
			// The tag can be on a branch that was merged since.
			if first, err := l.repo.commit(commit + "^1"); err != nil || base == tagged && first != tagged {
				return "", nil, err
			}
		}
		if aside != "" {
			base, suspects = commit, nil // it has files that passed, even if the tag isn't there yet
			continue
		}
		suspects = append(suspects, commit)
	}
	if len(suspects) == 0 || len(suspects) > maxAside {
		return "", nil, nil
	}
	return base, suspects, nil
}

// fork sets aside what came after the last verified commit, because waiting pieces of
// work can't land on a commit that fails. It reports whether it dealt with that.
func (l *lander) fork(ctx context.Context, head string, waiting int) (busy bool, err error) {
	base, suspects, err := l.unverified(head)
	if err != nil || len(suspects) == 0 {
		return false, err
	}
	if !l.sure && !l.searches.wasRetried(head) {
		// Trying again is cheaper than taking anyone's work out.
		failed, _, err := l.tryAll(ctx, head, l.stage)
		if err != nil {
			return false, err
		}
		if len(failed) == 0 {
			fmt.Fprintf(l.out, "%s failed and then passed, verifying it again\n", short(head))
			l.live.respond("retest", "the failure didn't repeat")
			l.searches.retry(head)
			return true, nil
		}
		l.sure = true
	}
	why := fmt.Sprintf("%d waiting to land, and %s could have broken it", waiting, commits(len(suspects)))
	message := fmt.Sprintf("Set aside %s to keep %s working\n\n%s failed, with %s.\nThis brings back the files of %s, the last commit to pass. trib puts back what didn't break it.\n\n",
		commits(len(suspects)), l.branch, short(head), why, short(base))
	for _, s := range suspects {
		message += asideTrailer + ": " + s + "\n"
	}
	// The tag says that these files passed.
	config, err := l.repo.config(base)
	if err != nil {
		return false, err
	}
	stage, err := config.stage(l.stage)
	if err != nil {
		return false, err
	}
	checks, err := l.planChecks(config, stage, base, nil)
	if err != nil {
		return false, err
	}
	for _, c := range checks {
		message += trailer(c.name, c.key, 0) + "\n"
	}
	tree, err := l.repo.tree(base)
	if err != nil {
		return false, err
	}
	commit, err := l.repo.commitTree(ctx, message, tree, head)
	if err != nil {
		return false, err
	}
	if moved, err := l.push(ctx, head, commit); err != nil || moved {
		return true, err
	}
	fmt.Fprintf(l.out, "%s is broken with %s; set aside in %s\n", l.branch, why, short(commit))
	l.live.respond("fork", why)
	l.live.forked(commit, "", nil, len(suspects))
	if f := l.report.Fork; f.open() {
		suspects = append(f.undecided(), suspects...) // still one fork, but with more to decide about
	}
	l.openFork(&Fork{Commit: commit, Base: base, Suspects: suspects})
	return true, nil
}

func (l *lander) openFork(f *Fork) {
	if l.stopTriage != nil {
		l.stopTriage()
	}
	l.report.Fork, l.triage, l.triageAfter, l.back = f, nil, time.Time{}, nil
}

// resume picks up a fork that an earlier process didn't finish. It goes by the
// branch's history, in case that process never got to report it.
func (l *lander) resume(head string) error {
	out, err := l.repo.git("log", "--first-parent", "--max-count=1", "--grep=^"+asideTrailer+": ",
		"--format=%H %(trailers:key="+asideTrailer+",valueonly,separator=%x20)", head)
	if err != nil {
		return err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		l.report.Fork = nil
		return nil
	}
	if f := l.report.Fork; f != nil && f.Commit == fields[0] {
		if !f.open() {
			return nil
		}
		fields = append(fields[:1], f.Suspects...) // it may have taken over some from another
	}
	f := &Fork{Commit: fields[0]}
	if last := l.report.Fork; last != nil && last.Commit == f.Commit {
		f.Base = last.Base
	}
	for _, s := range fields[1:] {
		if back, err := l.repo.putBack(s, f.Commit+".."+head); err != nil {
			return err
		} else if back == "" {
			f.Suspects = append(f.Suspects, s)
		}
	}
	if len(f.Suspects) == 0 {
		f = nil
	}
	l.report.Fork = f
	return nil
}

// putBack returns the merge in a range that put a commit back, or empty.
func (r Repo) putBack(commit, within string) (string, error) {
	return r.git("log", "--first-parent", "--max-count=1", "--grep=^"+backTrailer+": "+commit+"$", "--format=%H", within)
}

// tend moves a fork along: it starts the search for what to put back, and takes its
// answer. What can be put back is then the first in line.
func (l *lander) tend(ctx context.Context, head string) error {
	f := l.report.Fork
	if !f.open() || l.back != nil {
		return nil
	}
	if on, err := l.repo.contains(head, f.Commit); err != nil {
		return err
	} else if !on {
		l.openFork(nil) // someone rewrote the branch
		return nil
	}
	if l.triage == nil {
		if time.Now().Before(l.triageAfter) {
			return nil
		}
		side := newTrib(l.repo, apart(l.backend), l.out) // so that landing doesn't wait for it
		side.live = l.live                               // it knows which checks can't be trusted
		tr, items := &triage{done: make(chan struct{})}, f.undecided()
		ctx, cancel := context.WithCancel(ctx)
		l.triage, l.stopTriage = tr, cancel
		l.searches.wg.Go(func() {
			defer close(tr.done)
			defer cancel()
			tr.back, tr.out, tr.err = side.sort(ctx, head, l.stage, items)
		})
		return nil
	}
	select {
	case <-l.triage.done:
	default:
		return nil
	}
	tr := l.triage
	l.triage = nil
	if tr.err != nil {
		l.triageAfter = time.Now().Add(time.Minute)
		fmt.Fprintf(l.out, "couldn't find out what to put back, trying again in a minute: %v\n", tr.err)
		return nil
	}
	for _, o := range tr.out {
		fmt.Fprintf(l.out, "  left out %s %s: %s\n", short(o.Commit), o.Title, o.Why)
	}
	f.Out = append(f.Out, tr.out...)
	if l.back = tr.back; l.back == nil {
		l.endFork("")
	}
	return nil
}

// endFork records that every commit that was set aside is back or stays out.
func (l *lander) endFork(back string) {
	f, now := l.report.Fork, time.Now()
	f.Back, f.Ended = back, &now
	l.back, l.report.Held = nil, nil // what waited for this can be tried again
	fmt.Fprintln(l.out, f)
	l.live.forked(f.Commit, back, f.Out, len(f.Suspects))
}

// notPutBack follows up when the commits to put back don't fit what landed meanwhile.
func (l *lander) notPutBack(v Verdict) {
	f := l.report.Fork
	l.back = nil
	if f.Tries++; f.Tries < 3 {
		fmt.Fprintf(l.out, "can't put back what was set aside, sorting it again: %s\n", v.Why)
		return
	}
	for _, s := range f.undecided() {
		f.Out = append(f.Out, LeftOut{Commit: s, Title: l.repo.title(s), Why: v.Why})
	}
	l.endFork("")
}

// waitsForFork says whether work that can't land should wait until the fork is over,
// because it was made on top of commits that are set aside for now.
func (l *lander) waitsForFork(request string) (bool, error) {
	if !l.forks || !l.report.Fork.open() {
		return false, nil
	}
	for _, s := range l.report.Fork.undecided() {
		if on, err := l.repo.contains(request, s); err != nil || on {
			return on, err
		}
	}
	return false, nil
}

// explainFork adds to why some work was handed back, if it builds on a commit that
// was left out.
func (l *lander) explainFork(v *Verdict) {
	if l.report.Fork == nil {
		return
	}
	for _, o := range l.report.Fork.Out {
		if on, err := l.repo.contains(v.Request, o.Commit); err == nil && on {
			v.Why += fmt.Sprintf(", which goes on without %s: it %s", short(o.Commit), o.Why)
			return
		}
	}
}

// sort finds the commits that pass a stage together on top of head, and prepares the
// work that puts them there. The others are left out. items are oldest first.
func (t *Trib) sort(ctx context.Context, head, stage string, items []string) (back *Request, out []LeftOut, err error) {
	leave := func(item, why string) {
		out = append(out, LeftOut{item, t.repo.title(item), why})
		items = slices.DeleteFunc(slices.Clone(items), func(s string) bool { return s == item })
	}
	for unclear := 0; ; {
		var line []string // items again, each on top of the last
		tip := head
		for _, item := range items {
			next, conflicts, err := t.repo.replay(ctx, item, tip)
			if err != nil {
				return nil, nil, err
			}
			if conflicts != "" {
				why := "conflicts with newer work in " + conflicts
				if len(out) > 0 {
					why = "builds on what was left out, in " + conflicts
				}
				leave(item, why)
				continue
			}
			line, tip = append(line, next), next
		}
		if len(line) == 0 {
			return nil, out, nil
		}
		failed, trailers, err := t.tryAll(ctx, tip, stage)
		if err != nil {
			return nil, nil, err
		}
		if len(failed) == 0 {
			message := fmt.Sprintf("Put back %s\n\n%s\n", commits(len(items)), strings.Join(trailers, "\n"))
			tree, err := t.repo.tree(tip)
			if err != nil {
				return nil, nil, err
			}
			commit, err := t.repo.commitTree(ctx, message, tree, tip)
			return &Request{SHA: commit, Branch: "put-back-" + short(tip), Title: "Put back " + commits(len(items)),
				Time: time.Now(), restores: items}, out, err
		}
		answer, culprit, settled, err := t.blameOne(ctx, line, failed[0], nil)
		switch {
		case err != nil:
			return nil, nil, err
		case culprit != "":
			leave(items[slices.Index(line, culprit)], "broke "+failed[0].name)
		case settled:
			return nil, nil, fmt.Errorf("%s: %s", failed[0].name, answer)
		default:
			if unclear++; unclear == 3 {
				for _, item := range slices.Clone(items) {
					leave(item, fmt.Sprintf("may have broken %s, but its results keep changing", failed[0].name))
				}
				return nil, out, nil
			}
		}
	}
}

// tryAll runs a stage's checks on a commit from nothing. It returns those that failed,
// or evidence for all of them.
func (t *Trib) tryAll(ctx context.Context, commit, stageName string) (failed []plannedCheck, trailers []string, err error) {
	config, err := t.repo.config(commit)
	if err != nil {
		return nil, nil, err
	}
	stage, err := config.stage(stageName)
	if err != nil {
		return nil, nil, err
	}
	checks, err := t.planChecks(config, stage, commit, nil)
	if err != nil {
		return nil, nil, err
	}
	results, errs := make([]Result, len(checks)), make([]error, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() {
			var job Job
			if job, errs[i] = t.job(c, commit); errs[i] == nil {
				results[i], errs[i] = t.backend.Run(ctx, job, io.Discard)
			}
		})
	}
	wg.Wait()
	for i, c := range checks {
		if !results[i].Passed {
			failed = append(failed, c)
		}
		trailers = append(trailers, trailer(c.name, c.key, results[i].Run))
	}
	return failed, trailers, errors.Join(errs...)
}

// replay makes the same change as a commit on top of another one, and returns the new
// commit or the files in which that conflicts. A merge's change is all that it merged.
func (r Repo) replay(ctx context.Context, commit, onto string) (replayed, conflicts string, err error) {
	// git merge-tree finds what to compare with from the history, so give it one in
	// which the commit's parent is what both sides have in common.
	base, err := r.commitTree(ctx, "base", commit+"^1^{tree}")
	if err != nil {
		return "", "", err
	}
	ours, err := r.commitTree(ctx, "ours", onto+"^{tree}", base)
	if err != nil {
		return "", "", err
	}
	theirs, err := r.commitTree(ctx, "theirs", commit+"^{tree}", base)
	if err != nil {
		return "", "", err
	}
	out, err := r.git("merge-tree", "--write-tree", "--name-only", "--no-messages", ours, theirs)
	tree, files, _ := strings.Cut(out, "\n")
	if exitCode(err) == 1 {
		return "", strings.ReplaceAll(files, "\n", ", "), nil
	} else if err != nil {
		return "", "", err
	}
	author, err := r.git("log", "-1", "--format=%an%n%ae", commit)
	if err != nil {
		return "", "", err
	}
	name, email, _ := strings.Cut(author, "\n")
	replayed, err = r.gitInput(ctx, fmt.Sprintf("%s\n\nThis is %s again, which trib had set aside.\n", r.title(commit), commit),
		"-c", "commit.gpgSign=false", "-c", "author.name="+name, "-c", "author.email="+email,
		"-c", "committer.name=trib", "-c", "committer.email=trib@localhost", "commit-tree", tree, "-p", onto)
	return replayed, "", err
}

func (r Repo) title(commit string) string {
	found, err := r.history(commit, 0, 1)
	if err != nil || len(found) == 0 {
		return short(commit)
	}
	return found[0].Title
}

// aside returns a commit that landed work of a branch and was then set aside, unless it
// was put back or the branch has it. Git counts the work as merged, so landing the
// branch would leave it out.
func (r Repo) aside(head, ref string) (string, error) {
	out, err := r.git("log", "--first-parent", "--grep=^"+asideTrailer+": ",
		"--format=%(trailers:key="+asideTrailer+",valueonly,separator=%x20)", head+".."+ref)
	if err != nil {
		return "", err
	}
	for _, s := range strings.Fields(out) {
		if started, err := r.contains(head, s); err != nil {
			return "", err
		} else if started {
			continue
		}
		parents, err := r.git("log", "-1", "--format=%P", s)
		if err != nil {
			return "", err
		}
		p := strings.Fields(parents)
		if len(p) < 2 {
			continue
		}
		if ours, err := r.contains(head, p[len(p)-1]); err != nil {
			return "", err
		} else if !ours {
			continue
		}
		if back, err := r.putBack(s, s+".."+ref); err != nil || back == "" {
			return s, err
		}
	}
	return "", nil
}

// retry asks for a commit to be verified again.
func (s *searches) retry(commit string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.again = commit
}

func (s *searches) wasRetried(commit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retried == commit
}

// respond records what trib does about a broken stage, and why that.
func (r *reporter) respond(response, why string) {
	r.update(func(rep *Report) {
		if o := rep.outage(); o != nil {
			o.Response, o.Why = response, why
		}
	})
}

// forked records what became of the commits that were set aside during an outage,
// which is usually over by the time that is known.
func (r *reporter) forked(aside, back string, out []LeftOut, among int) {
	r.update(func(rep *Report) {
		o := rep.outage()
		if i := slices.IndexFunc(rep.Outages, func(o Outage) bool { return o.Aside == aside }); i >= 0 {
			o = &rep.Outages[i]
		}
		if o == nil {
			return
		}
		o.Aside, o.Back, o.Among, o.Out = aside, back, among, nil
		for _, left := range out {
			o.Out = append(o.Out, left.Commit)
		}
	})
}
