package engine

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Nobody has to wait for an answer after handing work over, so whoever went on hears that
// some of it came back from the next command they run, whatever that is about.

// newsTime is how long a command that doesn't need the remote waits for news from it.
const newsTime = 3 * time.Second

// newsAge is how old news can be without asking again. A command may just have fetched.
const newsAge = 10 * time.Second

// cameBack is work from this clone that was handed back or needs restacking.
type cameBack struct {
	marker
	restack bool
	why     string
	branch  string // the local branch to mend it on, if there is one
	here    bool   // what is checked out builds on it
	newer   bool   // what is checked out is that branch, with commits that weren't handed over
}

// cameBack lists work that needs attention and that nobody handed over
// again. It leaves out what only other worktrees are about.
func (r Repo) cameBack(target string) ([]cameBack, error) {
	var rep QueueReport
	if err := r.readReport(protocol.Queue+target, &rep); err != nil {
		return nil, err
	}
	actions := map[RequestID]Verdict{}
	for _, v := range rep.Returned {
		actions[v.Request] = v
	}
	for _, v := range rep.Behind {
		if v.Refused || v.Restack {
			actions[v.Request] = v
		}
	}
	if len(actions) == 0 {
		return nil, nil
	}
	markers, err := r.markers(target)
	if err != nil {
		return nil, err
	}
	head, err := r.commit("HEAD")
	if err != nil {
		return nil, err
	}
	on, _ := r.commands().CurrentBranch(context.Background()) // none if HEAD is detached
	var found []cameBack
	for _, m := range markers {
		action, ok := actions[RequestID(m.id)]
		if !ok {
			continue
		}
		if again, err := r.handedOverSince(markers, actions, m); err != nil {
			return nil, err
		} else if again {
			continue
		}
		c := cameBack{marker: m, why: action.Why, restack: action.Restack}
		if c.here, err = r.contains(head, m.head); err != nil {
			return nil, err
		}
		if c.restack {
			// A held request only blocks work that still includes its old base.
			if c.here {
				found = append(found, c)
			}
			continue
		}
		out, err := r.git("for-each-ref", "--contains="+m.head, "--format=%(HEAD)%00%(worktreepath)%00%(refname:lstrip=2)", "refs/heads/")
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(out) {
			f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 3)
			if len(f) != 3 || f[0] != "*" && f[1] != "" && !c.here {
				continue // whoever works in that worktree hears of it there
			}
			if c.branch == "" || f[2] == m.branch {
				c.branch = f[2]
			}
		}
		c.newer = c.here && on == m.branch && head != m.head
		if c.here || c.branch != "" {
			found = append(found, c)
		}
	}
	return found, nil
}

// tellCameBack prints what came back, except the work on one branch. That is for a command
// which is about that work anyway.
func (t *Trib) tellCameBack(out io.Writer, target, except string) {
	found, err := t.repo.cameBack(target)
	if err != nil {
		return // this is only beside what the command is for
	}
	on, _ := t.repo.commands().CurrentBranch(context.Background())
	for _, c := range found {
		if c.marker.branch == except {
			continue
		}
		work := c.marker.branch
		if c.restack {
			fmt.Fprintf(out, "\nrestack needed on %s: %s\n", work, c.why)
			continue
		}
		fmt.Fprintf(out, "\nhanded back: %s (%s): %s\n", c.title, work, c.why)
		switch {
		case c.newer:
			fmt.Fprintln(out, "  Fix it here if your newer commits don't already, then run trib land.")
		case work == on:
			fmt.Fprintln(out, "  Fix it here, then run trib land.")
		case c.here:
			fmt.Fprintf(out, "  %s is built on it, so it can't land first. Fix it on %s and run trib land there. Then restack this branch, or merge %s into it.\n", on, work, work)
		default:
			fmt.Fprintf(out, "  Fix it on %s and run trib land there, or trib drop if it won't land after all.\n", work)
		}
		fmt.Fprintf(out, "  See what failed with trib explain -only %s\n", work)
	}
}

// listen asks the remote what came back while a command does something else. The function
// that it returns prints that. A remote that doesn't answer only means that there is no news.
func (t *Trib) listen(ctx context.Context, target string) (tell func()) {
	if shared, err := t.repo.hasRemote(); t.local || err != nil || !shared {
		return func() {}
	}
	if t.repo.fetchedWithin(newsAge) {
		return func() { t.tellCameBack(t.out, target, "") }
	}
	ctx, cancel := context.WithCancel(ctx)
	heard := make(chan error, 1)
	go func() { heard <- t.repo.fetchAnswers(ctx) }()
	return func() {
		defer cancel()
		select {
		case err := <-heard:
			if err == nil {
				t.tellCameBack(t.out, target, "")
			}
		case <-time.After(newsTime):
		}
	}
}

// fetchAnswers fetches only what says how work that was handed over is doing.
func (r Repo) fetchAnswers(ctx context.Context) error {
	defer r.lockRefs()()
	_, err := r.commands().Remote(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--prune", remoteName,
		"+"+protocol.Queue+"*:"+protocol.Queue+"*",
		"+"+protocol.Requests+"*:"+protocol.Requests+"*",
		"+"+git.Branch(protocol.RequestBranches).String()+"*:"+protocol.Branches+protocol.RequestBranches+"*")
	return err
}

// returned says whether these very commits were handed back and not handed over again.
func (r Repo) returned(target, branch, head string) (bool, error) {
	markers, err := r.markers(target)
	if err != nil {
		return false, err
	}
	id := RequestID(head) // of a request that is a commit on the branch
	if m, ok := requestFor(markers, branch, head); ok {
		id = RequestID(m.id)
	}
	var rep QueueReport
	if err := r.readReport(protocol.Queue+target, &rep); err != nil {
		return false, err
	}
	return verdict(rep.Returned, id) != nil, nil
}

// sayQueued says where work that was just handed over is in line, for whoever doesn't wait.
func (t *Trib) sayQueued(ctx context.Context, target, branch, request string) error {
	if err := t.repo.fetch(ctx, target); err != nil {
		return ctx.Err() // it was handed over, and only the answer is missing
	}
	progress := newLandProgress(t.out)
	done, err := t.answer(ctx, target, branch, request, progress, true)
	progress.clear()
	if done || err != nil {
		return err
	}
	next := "on a branch on top of this one if it needs this work, or else on one off " + target
	if goOn, err := t.repo.leavesInLine(target); err == nil && goOn {
		next = "here if it needs this work, or else on a branch off " + target
	}
	fmt.Fprintln(t.out, "No need to wait. Go on with what comes next: "+next+".\n"+
		"If this is handed back, the next trib command here says so. Skip polling. Run trib reconcile when you finish.")
	return nil
}

// handedOverSince says whether newer work with the same commits is in line.
func (r Repo) handedOverSince(markers []marker, returned map[RequestID]Verdict, was marker) (bool, error) {
	for _, m := range markers {
		if _, back := returned[RequestID(m.id)]; back || m.branch != was.branch || m.head == was.head {
			continue
		}
		if on, err := r.contains(m.head, was.head); err != nil || on {
			return on, err
		}
	}
	return false, nil
}
