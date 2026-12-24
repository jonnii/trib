package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

const (
	// cleanupEvery is how often to look for branches to delete.
	cleanupEvery = 5 * time.Minute
	// maxCleanup is the most branches that go at once. The first time there can be hundreds.
	maxCleanup = 50
)

// landedBranch is a branch whose newest commit the target has.
type landedBranch struct{ name, sha string }

// tidy deletes landed branches now and then. Trouble with that is worth a mention, but
// never stops anything from landing.
func (l *lander) tidy(ctx context.Context, ref string) {
	if l.hotfix != "" || time.Since(l.tidied) < cleanupEvery {
		return
	}
	l.tidied = time.Now()
	if err := l.deleteLanded(ctx, ref, l.tidied); err != nil && ctx.Err() == nil {
		fmt.Fprintf(l.out, "could not delete branches that landed: %v\n", err)
	}
}

// deleteLanded deletes the branches that landed long enough before now. Git can recreate
// any of them, since the target has all of their commits.
func (l *lander) deleteLanded(ctx context.Context, ref string, now time.Time) error {
	head, err := l.repo.commit(ref)
	if err != nil {
		return err
	}
	config, err := l.repo.config(head)
	if err != nil {
		return nil // whoever needs it says so
	}
	after, on := config.CleanupAfter()
	if !on {
		return nil
	}
	old, err := l.oldBranches(head, now.Add(-after))
	if err != nil || len(old) == 0 {
		return err
	}
	if old, err = l.unneeded(ctx, config, head, old); err != nil || len(old) == 0 {
		return err
	}
	return l.deleteBranches(ctx, old[:min(len(old), maxCleanup)])
}

// oldBranches lists the branches whose work trib landed by some time, if nothing has
// happened to them since. That the target has a branch isn't enough: this also goes for
// one that was just made and has no commits of its own yet.
func (l *lander) oldBranches(head string, by time.Time) (old []landedBranch, err error) {
	since, err := l.repo.git("rev-list", "--max-count=1", "--first-parent", "--before="+by.UTC().Format(time.RFC3339), head)
	if err != nil || since == "" {
		return nil, err
	}
	out, err := l.repo.git("for-each-ref", "--merged="+since, "--format=%(objectname) %(refname)", protocol.Branches)
	if err != nil {
		return nil, err
	}
	var all []landedBranch
	for line := range strings.Lines(out) {
		sha, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		name = strings.TrimPrefix(name, protocol.Branches)
		if name == l.branch || isHotfixBranch(name) || strings.HasPrefix(name, protocol.RequestBranches) || l.refused[name] == sha {
			continue
		}
		// Work can land on this one too.
		if queue, err := l.repo.ref(protocol.Queue + name); err != nil {
			return nil, err
		} else if queue == "" {
			all = append(all, landedBranch{name, sha})
		}
	}
	if len(all) == 0 {
		return nil, nil
	}

	out, err = l.repo.git("log", "--first-parent", "--format=%H "+trailers(landedTrailer), since)
	if err != nil {
		return nil, err
	}
	line, landed := map[string]bool{}, map[landedBranch]bool{} // line says whether each commit on it landed work
	for entry := range strings.Lines(out) {
		commit, trailer, _ := strings.Cut(strings.TrimSpace(entry), " ")
		var from Landing
		from.read(trailer)
		line[commit] = from.Request != ""
		if line[commit] {
			landed[landedBranch{from.Branch, string(from.Request)}] = true
		}
	}
	events, err := l.happened()
	if err != nil {
		return nil, err
	}
	last := map[string]Event{} // what was last on each branch
	for _, e := range events {
		switch e.Kind {
		case WorkStarted, WorkPushed, WorkHandedOver, WorkDropped:
			last[e.Branch] = e
		}
	}
	for _, b := range all {
		seen, known := last[b.name]
		if known && seen.Time.After(by) {
			continue
		}
		if !landed[b] {
			// It can also have landed with a branch on top of it. Then only the events
			// know that there was work on this one.
			if !known || seen.Commit != b.sha {
				continue
			}
			way, err := l.repo.git("rev-list", "--topo-order", "--ancestry-path", b.sha+".."+since)
			if err != nil {
				return nil, err
			}
			byLanding := false // whether the first commit on the line that has it landed work
			for _, commit := range strings.Fields(way) {
				if landing, on := line[commit]; on {
					byLanding = landing
				}
			}
			if !byLanding {
				continue
			}
		}
		old = append(old, b)
	}
	return old, nil
}

func (l *lander) happened() ([]Event, error) {
	if l.events != nil {
		return l.events.log.read()
	}
	return l.Events(l.branch)
}

// unneeded leaves out the branches that something still depends on.
func (l *lander) unneeded(ctx context.Context, config *Config, head string, old []landedBranch) ([]landedBranch, error) {
	u, err := l.repo.unlanded(l.branch, head, nil)
	if err != nil {
		return nil, err
	}
	needed := map[string]bool{} // branches by name, and commits
	for _, parents := range u.parents {
		for _, p := range parents {
			needed[p] = true
		}
	}
	if s := l.report.Stacks; s != nil {
		for branch, on := range s.On {
			if u.tips[branch] != "" {
				needed[on] = true
			}
		}
	}
	old = slices.DeleteFunc(old, func(b landedBranch) bool { return needed[b.name] || needed[b.sha] })
	var free []landedBranch
	for _, b := range old {
		// Whoever has to mend work that was taken out again may want its branch.
		if out, err := l.repo.lost(b.sha, head); err != nil {
			return nil, err
		} else if out != "" {
			continue
		}
		if out, err := l.repo.quarantined(b.sha, head); err != nil {
			return nil, err
		} else if out != "" {
			continue
		}
		free = append(free, b)
	}
	if config.Adapters.Forge == "" || len(free) == 0 {
		return free, nil
	}
	// A forge closes the pull requests of a branch that is gone, and those into it.
	branches := slices.Collect(maps.Keys(u.tips))
	for _, b := range free {
		branches = append(branches, b.name)
	}
	slices.Sort(branches)
	var answer adapter.PullsAnswer
	if err := l.repo.askAdapter(ctx, "trib-forge-"+config.Adapters.Forge, adapter.PullsRequest{Version: adapter.Version, Ask: "pulls",
		Remote: remoteName, Target: l.branch, Branches: branches}, &answer); err != nil {
		return nil, err
	}
	for _, p := range answer.Pulls {
		needed[p.Branch], needed[p.Into] = true, true
	}
	return slices.DeleteFunc(free, func(b landedBranch) bool { return needed[b.name] }), nil
}

// deleteBranches deletes branches that still are where trib saw them. One that isn't, or
// that the remote protects, doesn't keep the others.
func (l *lander) deleteBranches(ctx context.Context, old []landedBranch) error {
	args := []string{"push", "--porcelain", "--no-verify"}
	var deletes []string
	shas := map[string]string{}
	for _, b := range old {
		ref := git.Branch(b.name).String()
		shas[ref] = b.sha
		args = append(args, "--force-with-lease="+ref+":"+b.sha)
		deletes = append(deletes, ":"+ref)
	}
	out, err := l.repo.commands().Remote(ctx, append(append(args, remoteName), deletes...)...)
	e := Event{Kind: BranchesDeleted}
	var mirrors, said strings.Builder
	var problems []error
	answered := false
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 3)
		if len(f) != 3 {
			continue
		}
		ref := strings.TrimPrefix(f[1], ":")
		sha, name := shas[ref], strings.TrimPrefix(ref, "refs/heads/")
		if sha == "" {
			continue
		}
		answered = true
		switch {
		case f[0] == "-":
			e.Branches, e.Commits = append(e.Branches, name), append(e.Commits, sha)
			fmt.Fprintf(&mirrors, "delete %s\n", protocol.Branches+name)
			fmt.Fprintf(&said, "  %s was at %s\n", name, sha)
		case strings.HasPrefix(f[2], "[remote rejected]"):
			if l.refused == nil {
				l.refused = map[string]string{}
			}
			l.refused[name] = sha // asking again wouldn't help
			problems = append(problems, fmt.Errorf("%s: %s", name, f[2]))
		}
		// Otherwise somebody pushed to it or deleted it, which the next fetch shows.
	}
	if err != nil && !answered {
		return err
	}
	if len(e.Branches) > 0 {
		fmt.Fprintf(l.out, "%s\n%s", e, &said)
		l.events.record(e)
		if err := l.repo.updateRefs(mirrors.String()); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
