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
	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

const (
	// cleanupEvery is how often to look for branches to delete.
	cleanupEvery = 5 * time.Minute
	// maxCleanup is the most branches that go at once. The first time there can be hundreds.
	maxCleanup = 50
)

// LandedBranch is a branch whose newest commit the target has.
type LandedBranch struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"`
	// Due is when trib deletes it, unless Kept says why it doesn't.
	Due  *time.Time `json:"due,omitempty"`
	Kept string     `json:"kept,omitempty"`
}

// Why a branch stays though it has landed, or seems to.
const (
	keptTarget  = "other work lands on it"
	keptNew     = "it may be new, without commits of its own yet"
	keptOthers  = "trib didn't land it"
	keptBelow   = "a branch that hasn't landed builds on it"
	keptMending = "its work was taken out again, and may have to be mended"
	keptPull    = "an open pull request needs it"
)

// CleanupPreview is what trib watch -land would do about landed branches.
type CleanupPreview struct {
	After    string         `json:"after"` // how long branches stay after they landed
	Off      bool           `json:"off,omitempty"`
	Branches []LandedBranch `json:"branches"`
	// Problem is why the list can be wrong.
	Problem string `json:"problem,omitempty"`
}

// PreviewCleanup lists the branches that would be deleted, and those that stay though the
// target has all of them. It deletes nothing.
func (t *Trib) PreviewCleanup(ctx context.Context, branch string) (*CleanupPreview, error) {
	ref, shared, err := t.sync(ctx, branch)
	if err != nil {
		return nil, err
	}
	if !shared {
		return nil, fmt.Errorf("trib only deletes branches on a remote named %s, and there is none", remoteName)
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	if shallow, err := t.repo.git("rev-parse", "--is-shallow-repository"); err != nil {
		return nil, err
	} else if shallow == "true" {
		return nil, errors.New("this clone doesn't have the whole history, so it can't tell what landed; run git fetch --unshallow first")
	}
	after, on := config.CleanupAfter()
	if !on {
		after = cfg.DefaultCleanup
	}
	l := &lander{Trib: t, branch: branch}
	if err := t.repo.readReport(protocol.Queue+branch, &l.report); err != nil {
		return nil, err
	}
	p := &CleanupPreview{After: DurationText(after), Off: !on}
	if p.Branches, err = l.landedBranches(head, after); err != nil {
		return nil, err
	}
	if err := l.keepNeeded(ctx, config, head, p.Branches); errors.Is(err, errPulls) {
		p.Problem = err.Error()
	} else if err != nil {
		return nil, err
	}
	return p, nil
}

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
	all, err := l.landedBranches(head, after)
	if err != nil {
		return err
	}
	old := slices.DeleteFunc(all, func(b LandedBranch) bool { return b.Kept != "" || b.Due.After(now) || l.refused[b.Branch] == b.Commit })
	if len(old) == 0 {
		return nil
	}
	if err := l.keepNeeded(ctx, config, head, old); err != nil {
		return err
	}
	old = slices.DeleteFunc(old, func(b LandedBranch) bool { return b.Kept != "" })
	if len(old) == 0 {
		return nil
	}
	return l.deleteBranches(ctx, old[:min(len(old), maxCleanup)])
}

// landedBranches lists the branches that head has all of. Those whose work trib landed are
// due some time after that, or after the last thing that happened to them. That head has a
// branch isn't enough: this also goes for one that was just made and has no commits of its
// own yet.
func (l *lander) landedBranches(head string, after time.Duration) (all []LandedBranch, err error) {
	out, err := l.repo.git("for-each-ref", "--merged="+head, "--format=%(objectname) %(refname)", protocol.Branches)
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(out) {
		sha, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		name = strings.TrimPrefix(name, protocol.Branches)
		if name != l.branch && !isHotfixBranch(name) && !strings.HasPrefix(name, protocol.RequestBranches) && !strings.HasPrefix(name, protocol.AnnouncementBranches) {
			all = append(all, LandedBranch{Branch: name, Commit: sha})
		}
	}
	if len(all) == 0 {
		return nil, nil
	}

	out, err = l.repo.git("log", "--first-parent", "--format=%H %cI "+trailers(landedTrailer), head)
	if err != nil {
		return nil, err
	}
	type arrival struct {
		time  time.Time
		lands bool
	}
	type tip struct{ branch, commit string }
	line, landed := map[string]arrival{}, map[tip]time.Time{}
	for entry := range strings.Lines(out) { // newest first, so the first time that something landed counts
		f := strings.SplitN(strings.TrimSpace(entry), " ", 3)
		if len(f) < 2 {
			return nil, fmt.Errorf("unexpected output from git log: %q", entry)
		}
		when, err := time.Parse(time.RFC3339, f[1])
		if err != nil {
			return nil, err
		}
		var from Landing
		if len(f) == 3 {
			from.read(f[2])
		}
		line[f[0]] = arrival{when, from.Request != ""}
		if from.Request != "" {
			landed[tip{from.Branch, string(from.Request)}] = when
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
	announcements, err := l.repo.announcements("")
	if err != nil {
		return nil, err
	}
	for i := range all {
		b := &all[i]
		// Work can land on this one too.
		if queue, err := l.repo.ref(protocol.Queue + b.Branch); err != nil {
			return nil, err
		} else if queue != "" {
			b.Kept = keptTarget
			continue
		}
		if a := announcements[b.Branch]; a != nil && !a.dropped && a.head == b.Commit {
			b.Kept = keptNew
			continue
		}
		seen, known := last[b.Branch]
		when, ok := landed[tip{b.Branch, b.Commit}]
		if !ok {
			if _, on := line[b.Commit]; on {
				b.Kept = keptNew
				continue
			}
			b.Kept = keptOthers
			// It can also have landed with a branch on top of it. Then only the events
			// know that there was work on this one.
			if !known || seen.Commit != b.Commit {
				continue
			}
			way, err := l.repo.git("rev-list", "--topo-order", "--ancestry-path", b.Commit+".."+head)
			if err != nil {
				return nil, err
			}
			var first arrival // the first commit on the line that has it
			for commit := range strings.FieldsSeq(way) {
				if a, on := line[commit]; on {
					first = a
				}
			}
			if !first.lands {
				continue
			}
			b.Kept, when = "", first.time
		}
		if known && seen.Time.After(when) {
			when = seen.Time
		}
		due := when.Add(after)
		b.Due = &due
	}
	return all, nil
}

func (l *lander) happened() ([]Event, error) {
	if l.events != nil {
		return l.events.log.read()
	}
	return l.Events(l.branch)
}

// errPulls is why nothing is deleted while the forge can't say which pull requests are open.
var errPulls = errors.New("can't tell which branches have open pull requests")

// keepNeeded marks the branches that something still depends on.
func (l *lander) keepNeeded(ctx context.Context, config *Config, head string, all []LandedBranch) error {
	u, err := l.repo.unlanded(l.branch, head)
	if err != nil {
		return err
	}
	below := map[string]bool{} // branches by name, and commits
	for _, parents := range u.parents {
		for _, p := range parents {
			below[p] = true
		}
	}
	if s := l.report.Stacks; s != nil {
		for branch, on := range s.On {
			if u.tips[branch] != "" {
				below[on] = true
			}
		}
	}
	branches := slices.Collect(maps.Keys(u.tips))
	asks := false
	for i := range all {
		b := &all[i]
		if b.Kept != "" {
			continue
		}
		if below[b.Branch] || below[b.Commit] {
			b.keep(keptBelow)
			continue
		}
		// Whoever has to mend work that was taken out again may want its branch.
		reverted, err := l.repo.lost(b.Commit, head)
		if err != nil {
			return err
		}
		quarantined, err := l.repo.quarantined(b.Commit, head)
		if err != nil {
			return err
		}
		if reverted != "" || quarantined != "" {
			b.keep(keptMending)
			continue
		}
		branches, asks = append(branches, b.Branch), true
	}
	if config.Adapters.Forge == "" || !asks {
		return nil
	}
	// A forge closes the pull requests of a branch that is gone, and those into it.
	slices.Sort(branches)
	var answer adapter.PullsAnswer
	if err := l.repo.askAdapter(ctx, "trib-forge-"+config.Adapters.Forge, adapter.PullsRequest{Version: adapter.Version, Ask: "pulls",
		Remote: remoteName, Target: l.branch, Branches: branches}, &answer); err != nil {
		return fmt.Errorf("%w: %w", errPulls, err)
	}
	needed := map[string]bool{}
	for _, p := range answer.Pulls {
		needed[p.Branch], needed[p.Into] = true, true
	}
	for i := range all {
		if b := &all[i]; b.Kept == "" && needed[b.Branch] {
			b.keep(keptPull)
		}
	}
	return nil
}

func (b *LandedBranch) keep(why string) { b.Due, b.Kept = nil, why }

// deleteBranches deletes branches that still are where trib saw them. One that isn't, or
// that the remote protects, doesn't keep the others.
func (l *lander) deleteBranches(ctx context.Context, old []LandedBranch) error {
	args := []string{"push", "--porcelain", "--no-verify"}
	var deletes []string
	shas := map[string]string{}
	for _, b := range old {
		ref := git.Branch(b.Branch).String()
		shas[ref] = b.Commit
		args = append(args, "--force-with-lease="+ref+":"+b.Commit)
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
