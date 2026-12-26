package engine

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// searches are the hunts for what broke, one per failing check, because
// different commits may have broken them. They run in the background so that a
// fix can be verified in the meantime.
type searches struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	running map[string]*search // by what the check asks; kept once answered
	failing map[string]bool    // what the checks that failed last time ask
	anew    bool               // whether to verify whatever failed again, since that may not have been its fault
	again   string             // a commit to verify again, since its failure may have been a fluke
	retried string             // the last commit that was
}

type search struct {
	check, asks string
	target      string // the commit that failed
	done        bool
	culprit     string // what broke it, if that was found
	cancel      context.CancelFunc
	found       time.Time // when it had an answer
	revert      *revert   // takes the culprit out, if that helps
}

// blame updates the searches after a plan's checks have run. It starts one for
// each failing check that doesn't have one, and drops those for checks that now
// pass, whose culprit no longer matters.
func (t *Trib) blame(ctx context.Context, branch string, p *plan, failing []plannedCheck) error {
	s := &t.searches
	s.mu.Lock()
	defer s.mu.Unlock()
	broken := map[string]bool{}
	var fresh []plannedCheck
	for _, c := range failing {
		broken[c.Asks()] = true
		one := s.running[c.Asks()]
		if one != nil && one.revert != nil && one.revert.landed != "" {
			// If the culprit is gone and the check still fails, something else
			// broke it too.
			gone, err := t.repo.contains(p.target, one.revert.landed)
			if err != nil {
				return err
			}
			if gone {
				one = nil
			}
		}
		if one == nil {
			fresh = append(fresh, c)
		}
	}
	for asks, one := range s.running {
		if !broken[asks] {
			one.cancel()
			delete(s.running, asks)
		}
	}
	s.failing = broken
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
	if len(batch) == 0 || len(batch) == 1 && !t.reverts {
		return nil // the commit that failed is the only suspect
	}
	found, _, err := t.evidence(p.target)
	if err != nil {
		return err
	}
	if s.running == nil {
		s.running = map[string]*search{}
	}
	if len(batch) == 1 {
		fmt.Fprintf(t.out, "making sure that %s broke it\n", short(p.target))
	} else {
		fmt.Fprintf(t.out, "finding what broke among %s\n", commits(len(batch)))
	}
	for _, c := range fresh {
		ctx, cancel := context.WithCancel(ctx)
		one := &search{check: c.name, asks: c.Asks(), target: p.target, cancel: cancel}
		s.running[c.Asks()] = one
		t.live.search(SearchStatus{Check: c.name, Command: c.Asks(), Among: len(batch)})
		s.wg.Go(func() {
			line, culprit, settled, err := t.blameOne(ctx, batch, c, found, 1)
			if culprit != "" && t.reverts {
				defer t.prepareRevert(ctx, branch, p.target, culprit, c, one)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				line = fmt.Sprintf("couldn't find what broke it: %v", err)
			}
			one.done = true
			fmt.Fprintf(t.out, "  %s: %s\n", c.name, line)
			t.live.search(SearchStatus{Check: c.name, Command: c.Asks(), Among: len(batch), Answer: line, Culprit: culprit})
			if culprit != "" {
				one.culprit = culprit
				t.live.blamed(culprit)
			}
			if !settled {
				cancel()
				delete(s.running, c.Asks()) // search again if it fails again
				if s.retried != p.target {
					t.live.respond("retest", "the failure didn't repeat")
					s.again = p.target
				}
			}
		})
	}
	return nil
}

// prepareRevert follows up a search that found a culprit. It leaves the revert
// for the lander.
func (t *Trib) prepareRevert(ctx context.Context, branch, target, culprit string, c plannedCheck, one *search) {
	if ctx.Err() != nil {
		return
	}
	t.live.fix(c.Asks(), nil, "")
	r, why, err := t.undo(ctx, branch, target, culprit, c)
	if err != nil {
		why = err.Error()
	}
	t.searches.mu.Lock()
	defer t.searches.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if why != "" {
		fmt.Fprintf(t.out, "  %s: not reverted, because %s\n", c.name, why)
	}
	if r != nil {
		t.live.respond("revert", short(culprit)+" broke it, and the check passes without that")
	}
	one.revert, one.found = r, time.Now()
	t.live.fix(c.Asks(), r, why)
}

// tryAgain says whether to verify a commit again that failed. That happens once,
// after a search that couldn't reproduce the failure.
func (s *searches) tryAgain(commit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.again != commit && !s.anew {
		return false
	}
	s.again, s.anew, s.retried = "", false, commit
	return true
}

// explained says whether it is known what broke a commit, for each check that failed, or
// still being looked for.
func (s *searches) explained(commit string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for asks := range s.failing {
		one := s.running[asks]
		if one == nil || one.target != commit || one.culprit == "" && one.done {
			return false
		}
	}
	return true
}

// blameOne searches a batch, oldest first, whose last commit failed a check. It
// runs the newest commit's version of the command throughout, so that it asks
// the same question of every commit. The answer is settled unless the check gave
// different results for the same commit. rounds is how often the culprit has to fail again, and
// the commit before it to pass.
func (t *Trib) blameOne(ctx context.Context, batch []string, c plannedCheck, found passes, rounds int) (line, culprit string, settled bool, err error) {
	passes := func(commit string) (bool, error) {
		job, err := t.job(ctx, c, commit)
		if err != nil {
			return false, err
		}
		job.Aside = true
		res, err := t.runForgiving(ctx, t.backend, c, job, io.Discard)
		return res.Passed, err
	}
	if batch, err = t.changing(c, batch); err != nil {
		return "", "", false, err
	}
	// batch[bad] failed, and everything before batch[good] is taken to pass.
	good, bad := 0, len(batch)-1
	for good < bad {
		mid := (good + bad) / 2
		in, err := t.input(c, batch[mid])
		if err != nil {
			return "", "", false, err
		}
		then := c
		then.key = in.key(c)
		ok := t.proof(then, found) != "" && !t.doubts(then)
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
	before, err := t.repo.commit(suspect + "^1")
	if err != nil {
		return "", "", false, err
	}
	for round := range rounds {
		ok, err := passes(suspect)
		if err != nil {
			return "", "", false, err
		}
		if ok {
			return fmt.Sprintf("flaky, %s failed and then passed", short(suspect)), "", false, nil
		}
		if ok, err = passes(before); err != nil {
			return "", "", false, err
		}
		if ok {
			continue
		}
		if bad == 0 && round == 0 {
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

// changing returns the commits of a batch that changed what a check sees. The others
// can't have broken it. If none did, it returns the first, for the search to find that
// the commit before it fails too.
func (t *Trib) changing(c plannedCheck, batch []string) (changed []string, err error) {
	if len(c.Files) == 0 || c.all {
		return batch, nil
	}
	last, err := t.input(c, batch[0]+"^1")
	if err != nil {
		return nil, err
	}
	for _, commit := range batch {
		in, err := t.input(c, commit)
		if err != nil {
			return nil, err
		}
		if in.tree != last.tree {
			changed = append(changed, commit)
		}
		last = in
	}
	if len(changed) == 0 {
		return batch[:1], nil
	}
	return changed, nil
}
