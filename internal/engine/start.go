package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Work is announced, and given up, by putting an empty commit with one of these
// trailers beside its branch. Older clients put it on the branch itself.
// Both name the branch so stacked work never inherits the announcement.
const (
	startTrailer = "Trib-Start"
	dropTrailer  = "Trib-Drop"
)

// workCommit is a commit that hasn't landed.
type workCommit struct {
	sha     string
	parents []string
	title   string
	time    time.Time // when it was first made, whatever was rebased since
	starts  string    // the branch it announces
	drops   string    // the branch it gives up
	mends   string    // the stage that it is a hotfix for
	empty   bool      // it changes no files
	by      Makers    // what it says about who made it
	at      int       // its place among the others; a commit comes before its parents
}

// says reports whether a commit is only there to tell trib something.
func (c workCommit) says() bool { return c.empty && c.starts+c.drops != "" }

// log runs git log on the commits that lead to some others and that head doesn't have.
func (r Repo) log(head string, tips []string, args ...string) (string, error) {
	args, revisions := append([]string{"log"}, args...), append([]string{"^" + head}, tips...)
	if len(revisions) < 1000 {
		return r.git(append(args, revisions...)...)
	}
	// That could be too much for a command line.
	return r.commands().Input(context.Background(), strings.Join(revisions, "\n")+"\n", append(args, "--stdin")...)
}

// work lists the commits that lead to some others and that head doesn't have. A commit
// comes before its parents.
func (r Repo) work(head string, tips ...string) ([]workCommit, error) {
	out, err := r.log(head, tips, "--topo-order", "--boundary", "--format=%m%x00%H%x00%P%x00%T%x00%aI%x00"+
		trailers(startTrailer)+"%x00"+trailers(dropTrailer)+"%x00"+trailers(hotfixForTrailer)+"%x00"+
		eachTrailer(agentTrailer)+"%x00"+eachTrailer(personTrailer)+"%x00%s")
	if err != nil {
		return nil, err
	}
	var found []workCommit
	trees := map[string]string{}
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 11)
		if len(f) != 11 {
			return nil, fmt.Errorf("unexpected output from git log: %q", line)
		}
		trees[f[1]] = f[3]
		if f[0] == "-" {
			continue // head has it, and it is only here for its files
		}
		when, err := time.Parse(time.RFC3339, f[4])
		if err != nil {
			return nil, err
		}
		found = append(found, workCommit{sha: f[1], parents: strings.Fields(f[2]), time: when,
			starts: f[5], drops: f[6], mends: f[7], title: f[10], at: len(found),
			by: readMakers(strings.Split(f[8], "\x01"), strings.Split(f[9], "\x01"))})
	}
	for i := range found {
		c := &found[i]
		c.empty = len(c.parents) == 1 && trees[c.sha] == trees[c.parents[0]]
	}
	return found, nil
}

// announced returns the newest announcement of a branch among its commits, and when the
// first one was made. It is nil if there is none.
func announced(commits []workCommit, branch string) (last *workCommit, began time.Time) {
	for i, c := range commits {
		if c.drops == branch && last != nil {
			break // that was about something else
		}
		if c.starts != branch {
			continue
		}
		if last == nil {
			last = &commits[i]
		}
		began = c.time
	}
	return last, began
}

// ownBranch returns the current branch and its newest commit, if that is a branch to
// work on, and fetches what it is meant to land on.
func (t *Trib) ownBranch(ctx context.Context, target string) (branch, head, ref string, err error) {
	branch, err = t.repo.commands().CurrentBranch(ctx)
	if err != nil {
		return "", "", "", errors.New("not on a branch; make one with git switch -c")
	}
	if branch == target {
		return "", "", "", fmt.Errorf("on %s, and work needs a branch of its own; make one with git switch -c", target)
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return "", "", "", err
	}
	if !shared {
		return "", "", "", fmt.Errorf("nobody else would see it without a remote named %s", remoteName)
	}
	head, err = t.repo.commit("HEAD")
	return branch, head, ref, err
}

// Start shows that somebody works on something, before there is anything to push.
func (t *Trib) Start(ctx context.Context, target, title string) error {
	if title = strings.Join(strings.Fields(title), " "); title == "" {
		return errors.New("start needs a title, such as trib start \"Show pull requests\"")
	}
	branch, head, ref, err := t.ownBranch(ctx, target)
	if err != nil {
		return err
	}
	state := t.repo.submissionState(target)
	defer t.tellCameBack(t.out, state, "")
	work, err := t.repo.work(ref, head)
	if err != nil {
		return err
	}
	if len(work) > 0 {
		if _, pending, err := t.repo.pending(state, branch, head); err != nil {
			return err
		} else if goOn, err := state.leavesInLine(); err != nil {
			return err
		} else if pending && !goOn {
			return fmt.Errorf("the work on %s is still queued to land, and this would take it back\n"+
				"use another branch for what comes next, on top of this one if it needs this work", branch)
		}
	}
	old, err := t.repo.notice(branch)
	if err != nil {
		return err
	}
	_, began := announced(work, branch)
	if old != nil && !old.dropped {
		shown, err := t.repo.ref(protocol.Branches + branch)
		if err != nil {
			return err
		}
		if shown != "" {
			began = old.began
			if old.title == title && old.head == head && shown == head && branchState(old.when) == "active" {
				fmt.Fprintf(t.out, "%s is already announced as %q\n", branch, title)
				return nil
			}
		}
	}
	next := announcement{head: head, title: title, began: began}
	if err := t.tell(ctx, branch, next, old, nil); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "announced %q on %s\ncommit and push there as you go; it clears by itself once it lands, and trib drop clears it if it won't\n", title, branch)
	return nil
}

// Drop withdraws every outstanding request on this branch in the same push
// that hides it. A later commit must not bring a withdrawn request back.
func (t *Trib) Drop(ctx context.Context, target string) error {
	branch, head, ref, err := t.ownBranch(ctx, target)
	if err != nil {
		return err
	}
	shown, err := t.repo.ref(protocol.Branches + branch)
	if err != nil {
		return err
	}
	old, err := t.repo.notice(branch)
	if err != nil {
		return err
	}
	work, err := t.repo.work(ref, head)
	if err != nil {
		return err
	}
	visible := old != nil && !old.dropped && old.head == shown
	if !visible && shown != "" && len(work) > 0 {
		landed, err := t.repo.contains(ref, shown)
		if err != nil {
			return err
		}
		dropped := work[0].drops == branch || old != nil && old.dropped && old.head == head
		visible = !landed && (shown != head || !dropped)
	}
	if !visible {
		fmt.Fprintf(t.out, "nothing to drop, %s isn't shown as work in progress\n", branch)
		return nil
	}
	title := "Drop the work on " + branch
	last, began := announced(work, branch)
	if old != nil && old.title != "" {
		title, began = old.title, old.began
	} else if last != nil {
		title = last.title
	}
	targets := []string{target}
	if stage := t.repo.hotfixFor(ctx, branch); stage != "" && target != hotfixBranch(stage) {
		targets = append(targets, hotfixBranch(stage))
	}
	var withdraw git.Transaction
	for _, into := range targets {
		requests, err := t.repo.markers(into)
		if err != nil {
			return err
		}
		for _, m := range requests {
			if m.branch == branch && (m.name == branch || m.name == earlierName(branch, m.head)) {
				withdraw = append(withdraw, git.RefUpdate{Ref: git.Ref(m.ref), Old: m.id})
			}
		}
	}
	next := announcement{head: head, title: title, began: began, dropped: true}
	if err := t.tell(ctx, branch, next, old, withdraw); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "dropped %s; its commits are still there, and pushing another one brings it back\n", branch)
	return nil
}

func (r Repo) notice(branch string) (*announcement, error) {
	all, err := r.announcements(branch)
	return all[branch], err
}

// Publish the branch and its notice together, without moving local HEAD.
// Keep using the same namespace on replacement to avoid duplicate notices.
func (t *Trib) tell(ctx context.Context, branch string, next announcement, old *announcement, withdraw git.Transaction) error {
	trailer := startTrailer
	if next.dropped {
		trailer = dropTrailer
	}
	message := fmt.Sprintf("%s\n\n%s: %s\n", next.title, trailer, branch)
	if !next.began.IsZero() {
		message += beganTrailer + ": " + next.began.Format(time.RFC3339) + "\n"
	}
	if stage := t.repo.hotfixFor(ctx, branch); stage != "" {
		message += hotfixForTrailer + ": " + stage + "\n"
	}
	id, err := t.repo.emptyCommit(ctx, next.head, t.by.message(message))
	if err != nil {
		return err
	}
	tx := git.Transaction{{Mode: git.FastForward, Ref: git.Branch(branch), New: next.head}}
	tx = append(tx, withdraw...)
	push := func(ref, prior string) error {
		return t.repo.commands().Push(ctx, remoteName, append(tx, git.RefUpdate{Ref: git.Ref(ref), Old: prior, New: id}))
	}
	if old != nil {
		return push(old.ref, old.id)
	}
	err = push(protocol.Announcements+branch, "")
	if err == nil || ctx.Err() != nil || strings.Contains(err.Error(), "stale info") {
		return err
	}
	if fallback := push("refs/heads/"+protocol.AnnouncementBranches+branch, ""); fallback != nil {
		return errors.Join(err, fallback)
	}
	return nil
}
