package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// Work is announced, and given up, by putting an empty commit with one of these
// trailers on its branch. Like handing work over, that takes nothing but a push to that
// branch. Both name the branch, so that a branch made from another one doesn't take over
// what was said about that.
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
	asks    string    // the branch it asks to land on
	mends   string    // the stage that it is a hotfix for
	empty   bool      // it changes no files
	by      Makers    // what it says about who made it
	at      int       // its place among the others; a commit comes before its parents
}

// says reports whether a commit is only there to tell trib something.
func (c workCommit) says() bool { return c.empty && c.starts+c.drops+c.asks != "" }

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
		trailers(startTrailer)+"%x00"+trailers(dropTrailer)+"%x00"+trailers(requestTrailer)+"%x00"+trailers(hotfixForTrailer)+"%x00"+
		eachTrailer(agentTrailer)+"%x00"+eachTrailer(personTrailer)+"%x00%s")
	if err != nil {
		return nil, err
	}
	var found []workCommit
	trees := map[string]string{}
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 12)
		if len(f) != 12 {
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
			starts: f[5], drops: f[6], asks: f[7], mends: f[8], title: f[11], at: len(found),
			by: readMakers(strings.Split(f[9], "\x01"), strings.Split(f[10], "\x01"))})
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
	defer t.tellCameBack(t.out, target, "")
	work, err := t.repo.work(ref, head)
	if err != nil {
		return err
	}
	if len(work) > 0 {
		if _, pending, err := t.repo.pending(target, branch, work); err != nil {
			return err
		} else if goOn, err := t.repo.leavesInLine(target); err != nil {
			return err
		} else if pending && !goOn {
			return fmt.Errorf("the work on %s is still queued to land, and this would take it back\n"+
				"use another branch for what comes next, on top of this one if it needs this work", branch)
		}
	}
	if last, _ := announced(work, branch); last != nil && last.title == title && work[0].drops == "" {
		shown, when, err := t.repo.shown(branch)
		if err != nil {
			return err
		}
		if shown == head && branchState(when) == "active" {
			fmt.Fprintf(t.out, "%s is already announced as %q\n", branch, title)
			return nil
		}
	}
	if err := t.tell(ctx, branch, head, title, startTrailer); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "announced %q on %s\ncommit and push there as you go; it clears by itself once it lands, and trib drop clears it if it won't\n", title, branch)
	return nil
}

// Drop stops showing the work on a branch. It leaves its commits alone, and pushing
// anything on top brings it back.
func (t *Trib) Drop(ctx context.Context, target string) error {
	branch, head, ref, err := t.ownBranch(ctx, target)
	if err != nil {
		return err
	}
	shown, _, err := t.repo.shown(branch)
	if err != nil {
		return err
	}
	if shown != "" {
		if landed, err := t.repo.contains(ref, shown); err != nil {
			return err
		} else if landed {
			shown = ""
		}
	}
	work, err := t.repo.work(ref, head)
	if err != nil {
		return err
	}
	if shown == "" || len(work) == 0 || shown == head && work[0].drops != "" {
		fmt.Fprintf(t.out, "nothing to drop, %s isn't shown as work in progress\n", branch)
		return nil
	}
	if err := t.tell(ctx, branch, head, "Drop the work on "+branch, dropTrailer); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "dropped %s; its commits are still there, and pushing another one brings it back\n", branch)
	return nil
}

// shown returns the newest commit that the remote has on a branch, and when that was
// made. It is empty if the remote doesn't have the branch.
func (r Repo) shown(branch string) (commit string, when time.Time, err error) {
	out, err := r.git("for-each-ref", "--format=%(objectname) %(committerdate:iso-strict)", protocol.Branches+branch)
	if err != nil || out == "" {
		return "", time.Time{}, err
	}
	commit, date, _ := strings.Cut(out, " ")
	when, err = time.Parse(time.RFC3339, date)
	return commit, when, err
}

// tell puts an empty commit about a branch on top of it, here and on the remote.
func (t *Trib) tell(ctx context.Context, branch, head, title, trailer string) error {
	message := fmt.Sprintf("%s\n\n%s: %s\n", title, trailer, branch)
	if stage := t.repo.hotfixFor(ctx, branch); stage != "" {
		message += hotfixForTrailer + ": " + stage + "\n"
	}
	commit, err := t.repo.commands().Input(ctx, t.by.message(message),
		"-c", "commit.gpgSign=false", "commit-tree", head+"^{tree}", "-p", head)
	if err != nil {
		return err
	}
	if _, err := t.repo.commands().Remote(ctx, "push", "--quiet", "--no-verify", remoteName, commit+":refs/heads/"+branch); err != nil {
		return err
	}
	// It has the same files, so the checkout and staged files still fit.
	_, err = t.repo.git("update-ref", "-m", "trib", "refs/heads/"+branch, commit, head)
	return err
}
