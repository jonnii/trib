package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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
		trailers(startTrailer)+"%x00"+trailers(dropTrailer)+"%x00"+trailers(requestTrailer)+"%x00"+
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
			starts: f[5], drops: f[6], asks: f[7], title: f[10], at: len(found),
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
	work, err := t.repo.work(ref, head)
	if err != nil {
		return err
	}
	if len(work) > 0 {
		if _, pending, err := t.repo.pending(target, branch, work); err != nil {
			return err
		} else if pending {
			return fmt.Errorf("the work on %s is still in line to land, and this would take it back\n"+
				"wait for it with trib land, or use another branch for what comes next", branch)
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
	commit, err := t.repo.commands().Input(ctx, t.by.message(fmt.Sprintf("%s\n\n%s: %s\n", title, trailer, branch)),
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

// sayBranches prints the work that nobody has handed over.
const sayAtMost = 20

func sayBranches(out io.Writer, branches []Branch) {
	if len(branches) == 0 {
		return
	}
	var over []Branch
	branches = slices.DeleteFunc(slices.Clone(branches), func(b Branch) bool {
		if b.Pull.over() {
			over = append(over, b)
		}
		return b.Pull.over()
	})
	defer sayClosed(out, over)
	if len(branches) == 0 {
		return
	}
	fmt.Fprint(out, "\nbeing worked on:\n")
	var dormant []string
	said := 0
	for _, b := range branches {
		if b.State == "dormant" {
			dormant = append(dormant, b.Name)
			continue
		}
		if said++; said > sayAtMost {
			continue
		}
		fmt.Fprintf(out, "  %s (%s)\n           %s\n", b.Title, b.Name, b.progress())
		b.Extent.say(out, b.On, b.OnSource)
		if p := b.Pull; p != nil {
			fmt.Fprintf(out, "           %s\n", cmp.Or(p.why(), fmt.Sprintf("%s is approved: %s", p, p.URL)))
		}
	}
	if said > sayAtMost {
		fmt.Fprintf(out, "  and %d more\n", said-sayAtMost)
	}
	if len(dormant) > 0 {
		fmt.Fprintf(out, "  nothing for over a day on %s\n", strings.Join(dormant, ", "))
	}
}

// sayClosed prints the branches that are only left over from a closed pull request.
func sayClosed(out io.Writer, branches []Branch) {
	if len(branches) == 0 {
		return
	}
	fmt.Fprint(out, "\npull request closed, branch still there:\n")
	for _, b := range branches[:min(len(branches), sayAtMost)] {
		fmt.Fprintf(out, "  %s (%s)\n           %s was %s %s ago: %s\n", b.Pull.Title, b.Name, b.Pull, b.Pull.State, ago(*b.Pull.Ended), b.Pull.URL)
	}
	if len(branches) > sayAtMost {
		fmt.Fprintf(out, "  and %d more\n", len(branches)-sayAtMost)
	}
}

// progress says how far work has got.
func (b Branch) progress() string {
	done := commits(b.Commits)
	if b.Commits == 0 {
		done = "no commits yet"
	}
	if b.Started != nil {
		done = "started " + ago(*b.Started) + " ago, " + done
	}
	if b.State == "quiet" {
		return done + ", no activity for " + ago(b.Time)
	}
	if b.Started != nil && b.Commits == 0 {
		return done
	}
	return done + ", last active " + ago(b.Time) + " ago"
}

// ago is how long something has been, as people say it.
func ago(when time.Time) string {
	switch d := time.Since(when); {
	case d < time.Minute:
		return "under 1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
