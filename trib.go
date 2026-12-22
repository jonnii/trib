package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

var errChecksFailed = errors.New("checks failed")

// Trib ties a repository to a backend and somewhere to print.
type Trib struct {
	repo    Repo
	backend Backend
	out     io.Writer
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
	span := target
	if p.tagged != "" {
		span = p.tagged + ".." + target
	}
	count, err := t.repo.git("rev-list", "--count", span)
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Sscan(count, &p.pending); err != nil {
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

// Run verifies the newest commit on ref, running only the checks with no
// evidence, and moves the stage's tag to it if they all pass.
func (t *Trib) Run(ctx context.Context, ref, stageName string) error {
	p, err := t.plan(ref, stageName)
	if err != nil {
		return err
	}
	if p.pending == 0 {
		fmt.Fprintf(t.out, "%s is up to date at %s\n", p.stage.Tag(), short(p.tagged))
		return nil
	}
	past := "no tag yet"
	if p.tagged != "" {
		past = commits(p.pending) + " past the tag"
	}
	fmt.Fprintf(t.out, "%s: verifying %s (%s)\n", p.stage.Name, short(p.target), past)
	if _, err := t.runChecks(ctx, p.target, p.checks); err != nil {
		return err
	}
	if err := t.repo.moveTag(p.stage.Tag(), p.target, p.tagRaw); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "moved %s to %s\n", p.stage.Tag(), short(p.target))
	return nil
}

// runChecks runs the checks that have no evidence, all at once, and returns a
// trailer for each. It lets every check finish, so one run reports every failure.
func (t *Trib) runChecks(ctx context.Context, commit string, checks []plannedCheck) ([]string, error) {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards t.out and errs
		errs     []error
		failed   bool
		trailers = make([]string, len(checks))
	)
	for i, c := range checks {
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
				word, failed = "FAIL", true
			}
			fmt.Fprintf(t.out, "  %s  %-12s run %s, setup %s, queue %s\n",
				word, c.name, round(res.Run), round(res.Setup), round(res.Queue))
			if !res.Passed {
				t.out.Write(output.Bytes())
				return
			}
			trailers[i] = trailer(c.name, c.key, res.Run)
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if failed {
		return nil, errChecksFailed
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
func (t *Trib) Status(ref string) error {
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
