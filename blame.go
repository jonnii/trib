package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// blame finds which commit in a failed batch broke each failing check, and
// prints what it learns. It searches for each check separately, because
// different commits may have broken them.
func (t *Trib) blame(ctx context.Context, p *plan, failing []plannedCheck) error {
	if p.tagged == "" {
		return nil // nothing is known to have passed, so there is nowhere to start
	}
	// Follow first parents, so that a merged branch counts as the one change
	// that reached this branch.
	out, err := t.repo.git("rev-list", "--first-parent", "--reverse", p.tagged+".."+p.target)
	if err != nil {
		return err
	}
	batch := strings.Fields(out)
	if len(batch) < 2 {
		return nil // the commit that failed is the only suspect
	}
	found, err := t.repo.evidence(p.target)
	if err != nil {
		return err
	}
	fmt.Fprintf(t.out, "finding what broke among %s\n", commits(len(batch)))
	var wg sync.WaitGroup
	lines := make([]string, len(failing))
	errs := make([]error, len(failing))
	for i, c := range failing {
		wg.Go(func() { lines[i], errs[i] = t.blameOne(ctx, batch, c, found) })
	}
	wg.Wait()
	for i, c := range failing {
		if errs[i] != nil {
			return fmt.Errorf("%s: %w", c.name, errs[i])
		}
		fmt.Fprintf(t.out, "  %s: %s\n", c.name, lines[i])
	}
	return nil
}

// blameOne searches a batch, oldest first, whose last commit failed a check. It
// runs the newest commit's version of the command throughout, so that it asks
// the same question of every commit.
func (t *Trib) blameOne(ctx context.Context, batch []string, c plannedCheck, found map[string]string) (string, error) {
	passes := func(commit string) (bool, error) {
		res, err := t.backend.Run(ctx, Job{Check: c.name, Command: c.command, Commit: commit}, io.Discard)
		return res.Passed, err
	}
	// batch[bad] failed, and everything before batch[good] is taken to pass.
	good, bad := 0, len(batch)-1
	for good < bad {
		mid := (good + bad) / 2
		tree, err := t.repo.tree(batch[mid])
		if err != nil {
			return "", err
		}
		ok := found[evidenceKey(tree, c.command)] != ""
		if !ok {
			if ok, err = passes(batch[mid]); err != nil {
				return "", err
			}
		}
		if ok {
			good = mid + 1
		} else {
			bad = mid
		}
	}
	culprit := batch[bad]

	// One flaky failure is enough to send the search to the wrong commit, so the
	// culprit has to fail again and the commit before it has to pass.
	ok, err := passes(culprit)
	if err != nil {
		return "", err
	}
	if ok {
		return fmt.Sprintf("flaky, %s failed and then passed", short(culprit)), nil
	}
	before, err := t.repo.commit(culprit + "^1")
	if err != nil {
		return "", err
	}
	if ok, err = passes(before); err != nil {
		return "", err
	}
	if !ok {
		if bad == 0 {
			return fmt.Sprintf("already fails at %s, so nothing in this batch broke it", short(before)), nil
		}
		return fmt.Sprintf("no clear culprit, %s passed and then failed", short(before)), nil
	}
	subject, err := t.repo.git("log", "-1", "--format=%s (%an)", culprit)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("broken by %s %s", short(culprit), subject), nil
}
