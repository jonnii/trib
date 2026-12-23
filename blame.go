package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
)

// searches are the hunts for what broke, one per failing check, because
// different commits may have broken them. They run in the background so that a
// fix can be verified in the meantime.
type searches struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	running map[string]context.CancelFunc // by command; kept once answered
}

// blame updates the searches after a plan's checks have run. It starts one for
// each failing check that doesn't have one, and drops those for checks that now
// pass, whose culprit no longer matters.
func (t *Trib) blame(ctx context.Context, p *plan, failing []plannedCheck) error {
	s := &t.searches
	s.mu.Lock()
	defer s.mu.Unlock()
	broken := map[string]bool{}
	var fresh []plannedCheck
	for _, c := range failing {
		broken[c.command] = true
		if s.running[c.command] == nil {
			fresh = append(fresh, c)
		}
	}
	for command, cancel := range s.running {
		if !broken[command] {
			cancel()
			delete(s.running, command)
		}
	}
	t.live.update(func(r *Report) {
		r.Searches = slices.DeleteFunc(r.Searches, func(s SearchStatus) bool { return !broken[s.Command] })
	})
	// With no tag nothing is known to have passed, so there is nowhere to start.
	if len(fresh) == 0 || p.tagged == "" {
		return nil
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
	found, _, err := t.repo.evidence(p.target)
	if err != nil {
		return err
	}
	if s.running == nil {
		s.running = map[string]context.CancelFunc{}
	}
	fmt.Fprintf(t.out, "finding what broke among %s\n", commits(len(batch)))
	for _, c := range fresh {
		ctx, cancel := context.WithCancel(ctx)
		s.running[c.command] = cancel
		t.live.search(SearchStatus{Check: c.name, Command: c.command, Among: len(batch)})
		s.wg.Go(func() {
			line, culprit, settled, err := t.blameOne(ctx, batch, c, found)
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				line = fmt.Sprintf("couldn't find what broke it: %v", err)
			}
			fmt.Fprintf(t.out, "  %s: %s\n", c.name, line)
			t.live.search(SearchStatus{Check: c.name, Command: c.command, Among: len(batch), Answer: line, Culprit: culprit})
			if !settled {
				cancel()
				delete(s.running, c.command) // search again if it fails again
			}
		})
	}
	return nil
}

// blameOne searches a batch, oldest first, whose last commit failed a check. It
// runs the newest commit's version of the command throughout, so that it asks
// the same question of every commit. The answer is settled unless the check gave
// different results for the same commit.
func (t *Trib) blameOne(ctx context.Context, batch []string, c plannedCheck, found map[string]string) (line, culprit string, settled bool, err error) {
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
			return "", "", false, err
		}
		ok := found[evidenceKey(tree, c.command)] != ""
		if !ok {
			if ok, err = passes(batch[mid]); err != nil {
				return "", "", false, err
			}
		}
		if ok {
			good = mid + 1
		} else {
			bad = mid
		}
	}
	suspect := batch[bad]

	// One flaky failure is enough to send the search to the wrong commit, so the
	// culprit has to fail again and the commit before it has to pass.
	ok, err := passes(suspect)
	if err != nil {
		return "", "", false, err
	}
	if ok {
		return fmt.Sprintf("flaky, %s failed and then passed", short(suspect)), "", false, nil
	}
	before, err := t.repo.commit(suspect + "^1")
	if err != nil {
		return "", "", false, err
	}
	if ok, err = passes(before); err != nil {
		return "", "", false, err
	}
	if !ok {
		if bad == 0 {
			return fmt.Sprintf("already fails at %s, so nothing in this batch broke it", short(before)), "", true, nil
		}
		return fmt.Sprintf("no clear culprit, %s passed and then failed", short(before)), "", false, nil
	}
	subject, err := t.repo.git("log", "-1", "--format=%s (%an)", suspect)
	if err != nil {
		return "", "", false, err
	}
	return fmt.Sprintf("broken by %s %s", short(suspect), subject), suspect, true, nil
}
