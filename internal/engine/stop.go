package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Stop is a time when nothing lands, because checks fail on a commit that passed them
// before. Then what they say about other commits means nothing either. The cause is
// probably outside the repository: a full disk, a service that is down, a date.
type Stop struct {
	Commit string    `json:"commit"` // passed before, and fails now
	Checks []string  `json:"checks"`
	Output string    `json:"output,omitempty"` // the end of what they printed
	Since  time.Time `json:"since"`
	Next   time.Time `json:"next"`            // when that commit is tried again
	Tries  int       `json:"tries,omitempty"` // how often it was
	// Tried are the requests that were tried since. Each could be what mends it.
	Tried []string `json:"tried,omitempty"`
}

func (s *Stop) String() string {
	return fmt.Sprintf("the line is stopped: %s now fails on %s, which passed before, so the cause is probably outside the repository",
		strings.Join(s.Checks, ", "), short(s.Commit))
}

// verified returns the last commit of the branch that passed the stage that work has to
// pass to land, or empty.
func (l *lander) verified(head string) (string, error) {
	config, err := l.repo.config(head)
	if err != nil {
		return "", err
	}
	stage, err := config.Stage(l.stage)
	if err != nil {
		return "", err
	}
	_, tagged, err := l.repo.tag(stage.Tag())
	if err != nil || tagged == "" {
		return "", err
	}
	if on, err := l.repo.contains(head, tagged); err != nil || !on {
		return "", err
	}
	return tagged, nil
}

// environment says whether checks fail on a commit that is known to have passed them, in
// which case the line has to stop. It only counts if they do so twice.
func (l *lander) environment(ctx context.Context, good string, only func(plannedCheck) bool) (*Stop, error) {
	if good == "" {
		return nil, nil
	}
	want := func(c plannedCheck) bool {
		// A check that isn't trusted may have passed when it shouldn't.
		return !l.doubts(c) && (only == nil || only(c))
	}
	failed, _, _, err := l.tryAll(ctx, good, l.stage, want)
	if err != nil || len(failed) == 0 {
		return nil, err
	}
	failed, output, _, err := l.tryAll(ctx, good, l.stage, func(c plannedCheck) bool { return slices.Contains(names(failed), c.name) })
	if err != nil || len(failed) == 0 {
		return nil, err
	}
	return &Stop{Commit: good, Checks: names(failed), Output: tail(output)}, nil
}

// suspectEnvironment looks into checks that failed with some work. before are those that
// the branch fails without it too.
func (l *lander) suspectEnvironment(ctx context.Context, head string, failed []plannedCheck, before []string) (*Stop, error) {
	among := func(checks []plannedCheck) func(plannedCheck) bool {
		return func(c plannedCheck) bool {
			return slices.ContainsFunc(checks, func(f plannedCheck) bool { return f.name == c.name && f.Equal(c.Check) })
		}
	}
	var passed, others []plannedCheck
	for _, c := range failed {
		if slices.Contains(before, c.name) {
			others = append(others, c)
		} else if l.passes(head, c) {
			passed = append(passed, c)
		}
	}
	if len(passed) > 0 {
		if s, err := l.environment(ctx, head, among(passed)); err != nil || s != nil {
			return s, err
		}
	}
	if len(others) == 0 || l.examined == head {
		return nil, nil
	}
	good, err := l.verified(head)
	if err != nil || good == head {
		return nil, err
	}
	l.examined = head
	return l.environment(ctx, good, among(others))
}

// halt stops the line.
func (l *lander) halt(s *Stop) {
	s.Since = time.Now()
	s.Next = s.Since.Add(l.every)
	l.report.Stopped = s
	l.batch.forget()
	if l.groups != nil {
		l.groups.drop()
	}
	fmt.Fprintf(l.out, "%s\n%s", s, s.Output)
	l.live.respond("stop", fmt.Sprintf("%s fails on %s too, which passed before", strings.Join(s.Checks, ", "), short(s.Commit)))
}

// restart starts the line again if its checks pass on the commit that they failed on, or
// on the newest one, which may have what it takes now. It reports whether it did.
func (l *lander) restart(ctx context.Context, head string) (bool, error) {
	s := l.report.Stopped
	if time.Now().Before(s.Next) {
		return false, nil
	}
	commits := []string{s.Commit}
	if head != s.Commit {
		commits = append(commits, head)
	}
	for _, commit := range commits {
		tried := false
		failed, _, _, err := l.tryAll(ctx, commit, l.stage, func(c plannedCheck) bool {
			ours := slices.Contains(s.Checks, c.name)
			tried = tried || ours
			return ours
		})
		if err != nil {
			return false, err
		}
		if len(failed) > 0 || !tried && commit == s.Commit {
			continue
		}
		fmt.Fprintf(l.out, "%s passed on %s, so the line starts again after %s\n",
			strings.Join(s.Checks, ", "), short(commit), round(time.Since(s.Since)))
		l.report.Stopped = nil
		l.examined = ""
		l.batch = batchPolicy{landed: l.batch.landed}
		// What failed in the meantime may only have done so because of this.
		l.searches.forgive()
		for _, f := range l.later.all() {
			f.searches.forgive()
		}
		return true, nil
	}
	wait := maxRetry
	if s.Tries++; s.Tries < 16 {
		wait = min(l.every<<s.Tries, maxRetry)
	}
	s.Next = time.Now().Add(wait)
	return false, nil
}

// tryNew tries work that was handed over after the line stopped, once each. A change to
// the repository can be what it takes. It reports whether there was any.
func (l *lander) tryNew(ctx context.Context, head string, waiting []Request) (busy bool, err error) {
	s := l.report.Stopped
	s.Tried = slices.DeleteFunc(s.Tried, func(request string) bool { return !contains(waiting, request) })
	for _, q := range waiting {
		// Commit times are only good to a second.
		if q.reverts != "" || len(q.restores) > 0 || q.Time.Before(s.Since.Truncate(time.Second)) || slices.Contains(s.Tried, q.SHA) || !l.stands(q, nil) {
			continue
		}
		a, err := l.land(ctx, head, []Request{q})
		if err != nil {
			return false, err
		}
		if a.landed {
			s.Next = time.Now() // it may be over
		} else if a.why != "" || len(a.conflicts) > 0 {
			s.Tried = append(s.Tried, q.SHA)
			fmt.Fprintf(l.out, "%s doesn't start the line again, so it stays queued\n", short(q.SHA))
		}
		return true, nil
	}
	return false, nil
}

// forgive forgets why commits failed, and has the last one that did verified again.
func (s *searches) forgive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.anew = len(s.failing) > 0
	for command, one := range s.running {
		one.cancel()
		delete(s.running, command)
	}
}
