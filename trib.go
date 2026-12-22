package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

var errChecksFailed = errors.New("checks failed")

// failure is an errChecksFailed that says which checks.
type failure struct{ checks []plannedCheck }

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

	passed map[string]bool // keys of checks this process has seen pass
	failed string          // the last commit this process saw fail

	searches searches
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
	found, err := t.repo.evidence(target)
	if err != nil {
		return nil, err
	}
	tree, err := t.repo.tree(target)
	if err != nil {
		return nil, err
	}
	p.checks = planChecks(config, p.stage, tree, found)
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
	defer t.searches.wg.Wait()
	return t.verify(ctx, branch, p, shared)
}

// maxRetry is the longest Watch waits between attempts when something is broken.
const maxRetry = 5 * time.Minute

// Watch verifies the newest commit whenever the branch moves past the stage's
// tag, until ctx is cancelled. It checks a failing commit once and then waits
// for a newer one, while the search for what broke goes on. Anything else that goes wrong is retried, less and less often.
func (t *Trib) Watch(ctx context.Context, branch, stageName string, every time.Duration) error {
	fmt.Fprintf(t.out, "watching %s every %s\n", branch, every)
	defer t.searches.wg.Wait()
	wait := every
	for {
		p, shared, err := t.next(ctx, branch, stageName)
		if err == nil && p.pending > 0 && p.target != t.failed {
			err = t.verify(ctx, branch, p, shared)
		}
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil:
			wait = every
		case errors.Is(err, errChecksFailed):
			wait = every
			fmt.Fprintf(t.out, "%s failed, waiting for a newer commit\n", short(p.target))
		default:
			wait = max(every, min(wait*2, maxRetry))
			fmt.Fprintf(t.out, "trib: %v\nretrying in %s\n", err, wait)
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
	if _, err := t.runChecks(ctx, p.target, p.checks); err != nil {
		var f *failure
		if errors.As(err, &f) {
			t.failed = p.target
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
		return t.share(ctx, branch, p)
	}
	if err := t.repo.moveTag(p.stage.Tag(), p.target, p.tagRaw); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "moved %s to %s\n", p.stage.Tag(), short(p.target))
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
// trailer for each. It lets every check finish, so one run reports every failure.
func (t *Trib) runChecks(ctx context.Context, commit string, checks []plannedCheck) ([]string, error) {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards t.out and errs
		errs     []error
		failed   []plannedCheck
		trailers = make([]string, len(checks))
	)
	for i, c := range checks {
		// A pass is remembered so that retrying a refused push doesn't repeat it.
		mu.Lock()
		seen := t.passed[c.key]
		mu.Unlock()
		if seen {
			continue
		}
		if c.evidence != "" {
			mu.Lock()
			fmt.Fprintf(t.out, "  skip  %-12s already passed, evidence in %s\n", c.name, short(c.evidence))
			mu.Unlock()
			continue
		}
		wg.Go(func() {
			var output bytes.Buffer
			res, err := t.backend.Run(ctx, Job{Check: c.name, Command: c.command, Commit: commit}, &output)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
				return
			}
			word := "pass"
			if !res.Passed {
				word, failed = "FAIL", append(failed, c)
			}
			if res.Passed {
				output.Reset() // only failures are worth reading
			}
			fmt.Fprintf(t.out, "  %s  %-12s run %s, setup %s, queue %s\n%s",
				word, c.name, round(res.Run), round(res.Setup), round(res.Queue), output.Bytes())
			if !res.Passed {
				return
			}
			if t.passed == nil {
				t.passed = map[string]bool{}
			}
			t.passed[c.key] = true
			trailers[i] = trailer(c.name, c.key, res.Run)
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(failed) > 0 {
		return nil, &failure{failed}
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
		return errors.New("nothing staged to commit")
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
	trailers, err := t.runChecks(ctx, candidate, planChecks(config, stage, tree, nil))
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

// Status shows how far each stage has got and what the newest commit still needs.
func (t *Trib) Status(ctx context.Context, branch string) error {
	ref, _, err := t.sync(ctx, branch)
	if err != nil {
		return err
	}
	target, err := t.repo.commit(ref)
	if err != nil {
		return err
	}
	subject, err := t.repo.git("log", "-1", "--format=%s", target)
	if err != nil {
		return err
	}
	config, err := t.repo.config(target)
	if err != nil {
		return err
	}
	fmt.Fprintf(t.out, "%s is at %s %s\n", ref, short(target), subject)
	for _, stage := range config.Stages {
		p, err := t.plan(target, stage.Name)
		if err != nil {
			return err
		}
		switch {
		case p.tagged == "":
			fmt.Fprintf(t.out, "\n%s: not verified yet\n", stage.Name)
		case p.pending == 0:
			fmt.Fprintf(t.out, "\n%s: up to date, tag at %s\n", stage.Name, short(p.tagged))
			continue
		default:
			fmt.Fprintf(t.out, "\n%s: tag at %s, %s behind\n", stage.Name, short(p.tagged), commits(p.pending))
		}
		for _, c := range p.checks {
			if c.evidence != "" {
				fmt.Fprintf(t.out, "  proven   %-12s evidence in %s\n", c.name, short(c.evidence))
			} else {
				fmt.Fprintf(t.out, "  missing  %s\n", c.name)
			}
		}
	}
	return nil
}

func short(commit string) string { return commit[:min(len(commit), 8)] }

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}
