package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

const (
	// warnLimit is how long looking for conflicts may take before trib goes on without.
	warnLimit = 10 * time.Second
	// warnTips is with how much of the other work trib compares, the queue first and then
	// the branches that changed last. trib conflicts has no such limit.
	warnTips = 50
	// warnLines is how many other branches a warning names, and how many files of each.
	warnLines = 5
	// hotfixSetting marks a branch in git's settings as begun with trib hotfix.
	hotfixSetting = "tribHotfix"
)

// warnBeforeCommit compares what is staged with the work of others.
func (t *Trib) warnBeforeCommit(ctx context.Context, s *staged, target string, shadow bool) (predictions map[string]prediction) {
	branch, err := t.repo.commands().CurrentBranch(ctx)
	if err != nil {
		return // a detached HEAD isn't on its way anywhere
	}
	if t.repo.hotfixFor(ctx, branch) != "" {
		return
	}
	if shared, err := t.repo.hasRemote(); err != nil || !shared {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, warnLimit)
	defer cancel()
	ref, _, err := t.sync(ctx, target)
	if err != nil {
		t.sayUnwarned(ctx, err)
		return
	}
	// A merge that is about to be committed has settled the conflicts with its other parent.
	args := []string{"-c", "commit.gpgSign=false", "commit-tree", s.tree, "-p", s.head, "-m", "trib: staged files"}
	if merged := t.repo.mergeHead(); merged != "" {
		args = append(args, "-p", merged)
	}
	head, err := t.repo.commands().Run(ctx, args...)
	if err != nil {
		t.sayUnwarned(ctx, err)
		return
	}
	tip, q := t.warnOfConflicts(ctx, target, ref, head, branch)
	if shadow && q != nil && len(s.skip) == 0 && s.stage.Name == s.config.Stages[0].Name {
		return t.predict(ctx, s, tip, q, head, branch)
	}
	return nil
}

func (t *Trib) sayUnwarned(ctx context.Context, err error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	why, _, _ := strings.Cut(err.Error(), "\n")
	if ctx.Err() != nil {
		why = "it took too long"
	}
	fmt.Fprintln(t.out, "didn't look for conflicts with other work: "+why)
}

// warnOfConflicts says which other work a commit on a branch conflicts with, by what was
// last fetched. It never stops anything: whoever does the work decides what to do about it.
func (t *Trib) warnOfConflicts(ctx context.Context, target, ref, head, branch string) (tip string, q *Queue) {
	ctx, cancel := context.WithTimeout(ctx, warnLimit)
	defer cancel()
	tip, err := t.repo.commit(ref)
	if err != nil {
		t.sayUnwarned(ctx, err)
		return
	}
	q, err = t.readQueue(target, tip, false)
	if err != nil {
		t.sayUnwarned(ctx, err)
		return
	}
	found, err := t.conflicting(ctx, target, tip, q, head, branch)
	if err != nil {
		t.sayUnwarned(ctx, err)
		return
	}
	others, newest := 0, remoteName+"/"+target
	for _, c := range found {
		files := make([]string, 0, warnLines)
		for _, file := range c.Conflicts[:min(len(c.Conflicts), warnLines)] {
			if quoted := strconv.Quote(file); quoted != `"`+file+`"` {
				file = quoted
			}
			files = append(files, file)
		}
		where := strings.Join(files, ", ")
		if n := len(c.Conflicts) - len(files); n > 0 {
			where += fmt.Sprintf(" and %d more", n)
		}
		if c.State != "target" {
			if others++; others > warnLines {
				continue
			}
		}
		switch c.State {
		case "target":
			fmt.Fprintf(t.out, "warning: conflicts with %s in %s, so it can't land like this. Merge %s, or restack if this is part of a stack\n", target, where, newest)
		case "below":
			fmt.Fprintf(t.out, "warning: conflicts with %s, which this is built on and which changed, in %s. Restack this\n", c.Branch, where)
		case "active", "quiet":
			fmt.Fprintf(t.out, "warning: conflicts with %s, which isn't handed over yet, in %s. Whichever lands second has to be merged by hand\n", c.Branch, where)
		case string(QueueStateReturned):
			fmt.Fprintf(t.out, "warning: conflicts with %s, which was handed back, in %s. Whichever lands second has to be merged by hand\n", c.Branch, where)
		default:
			fmt.Fprintf(t.out, "warning: conflicts with %s, which is in line to land, in %s. If that lands first, merge %s after it has\n", c.Branch, where, newest)
		}
	}
	if more := others - warnLines; more > 0 {
		fmt.Fprintf(t.out, "warning: conflicts with %d more branches; trib conflicts lists them all\n", more)
	}
	return tip, q
}

// conflicting returns the target, if a commit conflicts with it, and then other work with
// conflicts of its own. A file is only listed for the lowest branch of a stack that has the
// conflict, and not again if it already conflicts with the target.
func (t *Trib) conflicting(ctx context.Context, target, tip string, q *Queue, head, branch string) ([]ConflictComparison, error) {
	var rep QueueReport
	if err := t.repo.readReport(protocol.Queue+target, &rep); err != nil {
		return nil, err
	}
	u := q.unlanded
	against := []ConflictComparison{{Branch: target, SHA: tip, State: "target"}}
	add := func(name, sha, state string) {
		if name != branch && !isHotfixBranch(name) && len(against) <= warnTips {
			against = append(against, ConflictComparison{Branch: name, SHA: sha, State: state})
		}
	}
	for _, r := range q.Requests {
		add(r.Branch, r.SHA, string(r.State))
	}
	for _, b := range u.pendingBranches(nil) {
		if b.State == "dormant" {
			continue
		}
		pull, err := t.repo.closed(rep.Pulls, b.Name, b.SHA)
		if err != nil {
			return nil, err
		}
		if !pull.over() {
			add(b.Name, b.SHA, b.State)
		}
	}
	if err := t.repo.compareAll(ctx, head, against, false); err != nil {
		return nil, err
	}
	in := map[string][]string{} // each branch's conflicts
	for _, c := range against[1:] {
		in[c.Branch] = c.Conflicts
	}
	below := map[string]bool{}
	for on, _ := u.on(branch, rep.Stacks); on != "" && !below[on]; on, _ = u.on(on, rep.Stacks) {
		below[on] = true
	}
	var found []ConflictComparison
	for i, c := range against {
		if i > 0 && len(c.Conflicts) > 0 {
			said := slices.Clone(against[0].Conflicts)
			seen := map[string]bool{c.Branch: true}
			for on, _ := u.on(c.Branch, rep.Stacks); on != "" && !seen[on]; on, _ = u.on(on, rep.Stacks) {
				if on == branch {
					said = c.Conflicts // it has an older version of this work, and restacking settles that
					break
				}
				seen[on] = true
				said = append(said, in[on]...)
			}
			c.Conflicts = slices.DeleteFunc(slices.Clone(c.Conflicts), func(file string) bool { return slices.Contains(said, file) })
		}
		if below[c.Branch] {
			c.State = "below"
		}
		if len(c.Conflicts) > 0 {
			found = append(found, c)
		}
	}
	return found, nil
}
