package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

var errChecksFailed = errors.New("checks failed")

// failure is an errChecksFailed that says which checks, and what they printed.
type failure struct {
	checks []plannedCheck
	output string
}

func (f *failure) Error() string        { return errChecksFailed.Error() }
func (f *failure) Is(target error) bool { return target == errChecksFailed }

// Trib ties a repository to a backend and somewhere to print.
type Trib struct {
	repo    Repo
	backend Backend
	out     io.Writer
	// local keeps to this repository. Otherwise, a repository with an origin
	// verifies origin's branch, and its tags are the ones that count.
	local bool

	passed map[string]time.Duration // how long checks this process has seen pass took, by key
	failed string                   // the last commit this process saw fail

	searches searches
	live     *reporter
}

func newTrib(repo Repo, backend Backend, out io.Writer) *Trib {
	return &Trib{repo: repo, backend: backend, out: &lockedWriter{w: out}}
}

// lockedWriter lets checks and searches print at the same time.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// sync fetches the branch and tags if they are shared, and returns the ref to
// verify.
func (t *Trib) sync(ctx context.Context, branch string) (ref string, shared bool, err error) {
	if t.local {
		return branch, false, nil
	}
	if shared, err = t.repo.hasRemote(); err != nil || !shared {
		return branch, false, err
	}
	if err := t.repo.fetch(ctx, branch); err != nil {
		return "", false, fmt.Errorf("%w\n(use -local to stay offline)", err)
	}
	return remoteName + "/" + branch, true, nil
}

// plan compares the evidence a stage needs with what history already holds.
type plan struct {
	target  string // the commit being verified
	stage   Stage
	tagRaw  string // what the tag ref holds now
	tagged  string // the commit it leads to
	pending int    // commits past the tag
	checks  []plannedCheck
	timings []Timing // from the evidence in history
}

type plannedCheck struct {
	name, command, key string
	evidence           string // commit holding passing evidence, or empty
}

func (t *Trib) plan(ref, stageName string) (*plan, error) {
	target, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	// The commit's own config decides what it has to pass.
	config, err := t.repo.config(target)
	if err != nil {
		return nil, err
	}
	p := &plan{target: target}
	if p.stage, err = config.stage(stageName); err != nil {
		return nil, err
	}
	if p.tagRaw, p.tagged, err = t.repo.tag(p.stage.Tag()); err != nil {
		return nil, err
	}
	if p.pending, err = t.repo.count(p.tagged, target); err != nil {
		return nil, err
	}
	found, timings, err := t.repo.evidence(target)
	if err != nil {
		return nil, err
	}
	tree, err := t.repo.tree(target)
	if err != nil {
		return nil, err
	}
	p.checks, p.timings = planChecks(config, p.stage, tree, found), timings
	return p, nil
}

func planChecks(config *Config, stage Stage, tree string, found map[string]string) []plannedCheck {
	var checks []plannedCheck
	for _, name := range stage.Checks {
		command := config.Checks[name]
		key := evidenceKey(tree, command)
		checks = append(checks, plannedCheck{name, command, key, found[key]})
	}
	return checks
}

// Run verifies the newest commit on a branch, running only the checks with no
// evidence, and moves the stage's tag to it if they all pass.
func (t *Trib) Run(ctx context.Context, branch, stageName string) error {
	p, shared, err := t.next(ctx, branch, stageName)
	if err != nil {
		return err
	}
	if p.pending == 0 {
		fmt.Fprintf(t.out, "%s is up to date at %s\n", p.stage.Tag(), short(p.tagged))
		return nil
	}
	defer t.startReporting(ctx)()
	defer t.searches.wg.Wait()
	err = t.verify(ctx, branch, p, shared)
	if err != nil && !errors.Is(err, errChecksFailed) {
		t.live.problem(err)
	}
	return err
}

// maxRetry is the longest Watch waits between attempts when something is broken.
const maxRetry = 5 * time.Minute

// Watch verifies the newest commit whenever the branch moves past the stage's
// tag, until ctx is cancelled. It checks a failing commit once and then waits
// for a newer one, while the search for what broke goes on. Anything else that
// goes wrong is retried, less and less often. If it lands work too, it does so
// one piece at a time, and verifies the branch in between.
func (t *Trib) Watch(ctx context.Context, branch, stageName string, every time.Duration, land bool) error {
	fmt.Fprintf(t.out, "watching %s every %s\n", branch, every)
	defer t.startReporting(ctx)()
	defer t.searches.wg.Wait()
	wait := every
	landWait := time.Duration(0)
	queue := &lander{Trib: t, branch: branch, stage: stageName}
	for {
		var p *plan
		var more bool
		var landErr error
		ref, shared, err := t.sync(ctx, branch)
		if err == nil && land {
			// Trouble with landing is no reason to stop verifying.
			more, landErr = queue.next(ctx, ref)
		}
		if err == nil {
			p, err = t.plan(ref, stageName)
		}
		if err == nil && p.pending > 0 && p.target != t.failed {
			err = t.verify(ctx, branch, p, shared)
		}
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil:
			wait = every
			t.live.problem(nil)
		case errors.Is(err, errChecksFailed):
			wait = every
			fmt.Fprintf(t.out, "%s failed, waiting for a newer commit\n", short(p.target))
		default:
			wait = max(every, min(wait*2, maxRetry))
			t.live.problem(err)
			fmt.Fprintf(t.out, "trib: %v\nretrying in %s\n", err, wait)
		}
		if landErr != nil {
			// The next attempt to land is what tells whether this is over.
			landWait = max(every, min(landWait*2, maxRetry))
			wait = max(wait, landWait)
			fmt.Fprintf(t.out, "trib: can't land: %v\nretrying in %s\n", landErr, wait)
		} else {
			landWait = 0
			if more {
				wait = 0
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func (t *Trib) next(ctx context.Context, branch, stageName string) (p *plan, shared bool, err error) {
	ref, shared, err := t.sync(ctx, branch)
	if err != nil {
		return nil, false, err
	}
	p, err = t.plan(ref, stageName)
	return p, shared, err
}

func (t *Trib) verify(ctx context.Context, branch string, p *plan, shared bool) error {
	past := "no tag yet"
	if p.tagged != "" {
		past = commits(p.pending) + " past the tag"
	}
	fmt.Fprintf(t.out, "%s: verifying %s (%s)\n", p.stage.Name, short(p.target), past)
	t.live.begin(t.repo, p, shared)
	_, err := t.runChecks(ctx, p.target, p.checks, t.live.check)
	t.live.timed(p.target)
	if err != nil {
		var f *failure
		if errors.As(err, &f) {
			t.failed = p.target
			t.live.state("failed")
			if err := t.blame(ctx, p, f.checks); err != nil {
				fmt.Fprintf(t.out, "couldn't look for what broke: %v\n", err)
			}
		}
		return err
	}
	if err := t.blame(ctx, p, nil); err != nil {
		return err
	}
	if shared {
		if err := t.share(ctx, branch, p); err != nil {
			return err
		}
		t.live.state("passed")
		return nil
	}
	if err := t.repo.moveTag(p.stage.Tag(), p.target, p.tagRaw); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "moved %s to %s\n", p.stage.Tag(), short(p.target))
	t.live.state("passed")
	return nil
}

// share moves the remote's tag to a commit that passed. If another machine moved
// the tag in the meantime, the newer of the two commits wins.
func (t *Trib) share(ctx context.Context, branch string, p *plan) error {
	tag, old := p.stage.Tag(), p.tagRaw
	for {
		pushErr := t.repo.pushTag(ctx, tag, p.target, old)
		if err := t.repo.fetch(ctx, branch); err != nil {
			return errors.Join(pushErr, err)
		}
		if pushErr == nil {
			fmt.Fprintf(t.out, "moved %s to %s on %s\n", tag, short(p.target), remoteName)
			return nil
		}
		raw, tagged, err := t.repo.tag(tag)
		if err != nil {
			return err
		}
		if raw == old {
			return pushErr // nobody moved it, so the push failed for another reason
		}
		if tagged != "" {
			pending, err := t.repo.count(tagged, p.target)
			if err != nil {
				return err
			}
			if pending == 0 {
				fmt.Fprintf(t.out, "%s was already moved to %s\n", tag, short(tagged))
				return nil
			}
		}
		old = raw
	}
}

// runChecks runs the checks that have no evidence, all at once, and returns a
// trailer for each. note hears how each one is getting on, unless it is nil. It lets every check finish, so one run reports every failure.
func (t *Trib) runChecks(ctx context.Context, commit string, checks []plannedCheck, note func(int, func(*CheckStatus))) ([]string, error) {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards t.out and errs
		errs     []error
		failed   []plannedCheck
		printed  strings.Builder
		trailers = make([]string, len(checks))
	)
	if note == nil {
		note = func(int, func(*CheckStatus)) {}
	}
	for i, c := range checks {
		// A pass is remembered so that retrying a refused push doesn't repeat it.
		mu.Lock()
		took, seen := t.passed[c.key]
		mu.Unlock()
		if seen {
			note(i, func(s *CheckStatus) { s.State = "passed" })
			if c.evidence == "" {
				trailers[i] = trailer(c.name, c.key, took)
			}
			continue
		}
		if c.evidence != "" {
			mu.Lock()
			fmt.Fprintf(t.out, "  skip  %-12s already passed, evidence in %s\n", c.name, short(c.evidence))
			mu.Unlock()
			continue
		}
		started := time.Now()
		note(i, func(s *CheckStatus) { s.State, s.Started = "running", &started })
		wg.Go(func() {
			var output bytes.Buffer
			res, err := t.backend.Run(ctx, Job{Check: c.name, Command: c.command, Commit: commit}, &output)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
				note(i, func(s *CheckStatus) { s.State, s.Started = "waiting", nil })
				return
			}
			word, state := "pass", "passed"
			if !res.Passed {
				word, state, failed = "FAIL", "failed", append(failed, c)
			}
			note(i, func(s *CheckStatus) { s.State, s.Seconds = state, res.Run.Seconds() })
			if res.Passed {
				output.Reset() // only failures are worth reading
			}
			fmt.Fprintf(t.out, "  %s  %-12s run %s, setup %s, queue %s\n%s",
				word, c.name, round(res.Run), round(res.Setup), round(res.Queue), output.Bytes())
			if !res.Passed {
				fmt.Fprintf(&printed, "%s:\n%s\n", c.name, output.Bytes())
				return
			}
			if t.passed == nil {
				t.passed = map[string]time.Duration{}
			}
			t.passed[c.key] = res.Run
			trailers[i] = trailer(c.name, c.key, res.Run)
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(failed) > 0 {
		return nil, &failure{failed, printed.String()}
	}
	return trailers, nil
}

// Commit runs a stage's checks against the staged files and, if they pass,
// commits them with the evidence as trailers. The checks see exactly what will
// be committed, so unstaged edits and stray files can't make them pass.
func (t *Trib) Commit(ctx context.Context, stageName string, gitArgs []string) error {
	tree, err := t.repo.git("write-tree")
	if err != nil {
		return err
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	if headTree, err := t.repo.tree(head); err != nil {
		return err
	} else if headTree == tree {
		// A merge is worth committing even if it leaves the files as they were.
		if _, err := t.repo.commit("MERGE_HEAD"); err != nil {
			return errors.New("nothing staged to commit")
		}
	}
	config, err := t.repo.config(tree)
	if err != nil {
		return err
	}
	stage, err := config.stage(stageName)
	if err != nil {
		return err
	}
	// Backends run commits, so wrap the staged files in one no branch points to.
	candidate, err := t.repo.git("-c", "commit.gpgSign=false", "commit-tree", tree, "-p", head, "-m", "trib: staged files")
	if err != nil {
		return err
	}
	fmt.Fprintf(t.out, "%s: checking staged files\n", stage.Name)
	trailers, err := t.runChecks(ctx, candidate, planChecks(config, stage, tree, nil), nil)
	if err != nil {
		return err
	}
	if now, err := t.repo.git("write-tree"); err != nil {
		return err
	} else if now != tree {
		return errors.New("staged files changed while the checks ran, so nothing was committed")
	}
	args := append([]string{"commit"}, gitArgs...)
	for _, tr := range trailers {
		args = append(args, "--trailer", tr)
	}
	summary, err := t.repo.git(args...)
	if err != nil {
		return err
	}
	fmt.Fprintln(t.out, summary)
	return nil
}

func short(commit string) string { return commit[:min(len(commit), 8)] }

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}
