package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Land hands over the current branch, to be merged into the target branch by
// whichever machine runs `trib watch -land`, and waits for the answer. Running it
// again carries on waiting, unless the work was handed back: then it tries again.
func (t *Trib) Land(ctx context.Context, target, title string, wait WaitOptions) error {
	branch, err := t.repo.commands().CurrentBranch(ctx)
	if err != nil {
		return errors.New("not on a branch, so there is nothing to hand over; make one with git switch -c")
	}
	if branch == target {
		return fmt.Errorf("already on %s; move your commits to a branch with git switch -c, then run trib land there", target)
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return err
	}
	if !shared {
		return fmt.Errorf("landing needs a remote named %s", remoteName)
	}
	if dirty, err := t.repo.git("status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	} else if dirty != "" {
		fmt.Fprintln(t.out, "note: uncommitted changes stay behind")
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	if err := t.checkLanding(head, ref, target); err != nil {
		return err
	}
	head, err = t.submit(ctx, submission{
		Head: git.CommitID(head), Base: git.Revision(ref),
		Branch: git.BranchName(branch), Target: git.BranchName(target), Title: title,
	})
	if err != nil {
		return err
	}
	if wait.NoWait {
		fmt.Fprintln(t.out, "not waiting; to see whether it landed, run trib land again")
		return nil
	}
	ctx, cancel := wait.context(ctx)
	defer cancel()
	return t.await(ctx, target, branch, head, wait.Interval)
}

func (t *Trib) checkLanding(head, ref, target string) error {
	if merge, err := t.repo.lost(head, ref); err != nil {
		return err
	} else if merge != "" {
		return fmt.Errorf("work on this branch broke %s and was reverted in %s, so landing it again would leave that work out\n"+
			"bring it back with: git merge %s && git revert %s\nthen fix it and run trib land again", target, short(merge), ref, short(merge)+"^2")
	}
	if s, err := t.repo.quarantined(head, ref); err != nil {
		return err
	} else if s != "" {
		var rep QueueReport
		if err := t.repo.readReport(protocol.Queue+target, &rep); err != nil {
			return err
		}
		if rep.Quarantine.open() && !rep.Quarantine.keeps(s) {
			return fmt.Errorf("%s was quarantined, because %s broke, and it has work from this branch; run trib land again once trib status says whether it is back", short(s), target)
		}
		return fmt.Errorf("work on this branch was quarantined in %s after %s broke, so landing it again would leave that work out\n"+
			"bring it back with: git merge %s && git cherry-pick -x -m 1 %s\nthen fix it and run trib land again", target, target, ref, short(s))
	}
	return nil
}

// await waits until a request lands or is handed back.
func (t *Trib) await(ctx context.Context, target, branch, request string, every time.Duration) error {
	started, hinted := time.Now(), false
	delay := min(time.Second, every)
	progress := pollProgress{out: t.out}
	say := progress.say
	for {
		if err := t.repo.fetch(ctx, target); err != nil {
			if ctx.Err() == nil {
				say("can't reach " + remoteName + ", trying again")
			}
		} else if done, err := t.answer(ctx, target, branch, request, say, true); done || err != nil {
			return err
		} else if !hinted && time.Since(started) > time.Minute && progress.last == nextInQueue {
			fmt.Fprintln(t.out, "still waiting, is trib watch -land running somewhere?")
			hinted = true
		}
		pause(ctx, delay)
		if ctx.Err() != nil {
			again := "trib land"
			if markers, err := t.repo.markers(target); err != nil {
				return errors.Join(ErrWaiting, err)
			} else if m, ok := requestFor(markers, branch, request); ok && m.stack != nil {
				again += " --stack"
			}
			fmt.Fprintf(t.out, "stopped waiting, but the work is still queued; to go on waiting, run %s again\n", again)
			return ErrWaiting
		}
		delay = min(every, delay*2)
	}
}

const nextInQueue = "next in the queue"

// answer looks at how a request is doing. It is done once the work has landed or
// was handed back.
func (t *Trib) answer(ctx context.Context, target, branch, request string, say func(string), confirmMissing bool) (done bool, err error) {
	head, err := t.repo.newest(target)
	if err != nil {
		return false, err
	}
	if landed, err := t.repo.contains(head, request); err != nil {
		return false, err
	} else if landed {
		return true, t.sayLanded(target, head, request)
	}
	q, err := t.readQueue(target, head, false)
	if err != nil {
		return false, err
	}
	ahead, mine := 0, (*Request)(nil)
	for i := range q.Requests {
		if q.Requests[i].SHA == request {
			mine = &q.Requests[i]
			break
		}
		if q.Requests[i].State != "returned" {
			ahead++
		}
	}
	switch {
	case mine == nil && confirmMissing:
		// Git can advertise the old target and then omit a request
		// deleted by the same landing. Confirm with one fresh view.
		if err := t.repo.fetch(ctx, target); err != nil {
			return false, nil // await retries transport failures
		}
		return t.answer(ctx, target, branch, request, say, false)
	case mine == nil:
		return false, fmt.Errorf("%s changed on %s after it was handed over, so it won't land; run trib land again", branch, remoteName)
	case mine.State == "returned":
		fmt.Fprintf(t.out, "handed back: %s\n", mine.Why)
		if mine.Log != "" {
			fmt.Fprintf(t.out, "\n%s\n\n", strings.TrimSpace(mine.Log))
		}
		if mine.consolidated() {
			fmt.Fprintln(t.out, "Use trib land --stack to retry or trib land --stack --abort to withdraw before changing the stack.")
			return true, ErrReturned
		}
		fmt.Fprintf(t.out, "To try again, fix it on %s and run the same command. %s is up to date here if you need to merge it.\n", branch, t.repo.at(target))
		return true, ErrReturned
	case q.Error != "":
		say("nothing can land right now: " + q.Error)
	case mine.State == "held" && mine.BlockedBy != "" && mine.Next != "":
		say("waiting: " + mine.Why + "\n" + mine.Next)
	case mine.State == "held" && mine.consolidated():
		say("waiting: " + mine.Why)
	case mine.State == "held" && mine.Pull != nil && (mine.Pull.State == "review" || mine.Pull.State == "changed"):
		say("waiting: " + mine.Why + "\nonce it is approved, it lands by itself, so nobody has to wait here")
	case q.Stopped != nil && mine.State != "checking":
		say("your work stays queued, but " + q.Stopped.String())
	case mine.State == "held":
		say("waiting: " + mine.Why)
	case mine.State == "checking":
		if mine.Ahead > 0 {
			say(fmt.Sprintf("checking it ahead of its turn, on top of %d that aren't on %s yet", mine.Ahead, target))
			break
		}
		if mine.Among > 0 {
			say(fmt.Sprintf("checking it merged with %s, in a group of %d beside others", target, mine.Among))
			break
		}
		line := "checking it merged with " + target
		if detail := q.Worker.ProgressText(); detail != "" {
			line += ", " + detail
		}
		say(line)
	case ahead > 0:
		line := "waiting behind " + strconv.Itoa(ahead) + " more"
		if detail := q.Worker.ProgressText(); detail != "" {
			line += ", " + detail
		}
		say(line)
	case q.Worker != nil && q.Worker.State == "quiet":
		say("next in the queue, worker reports stopped")
	case q.Worker != nil && q.Worker.OnlyChecks:
		say("queued, but landing is off: trib watch only checks " + target + " until it runs with -land")
	default:
		say(nextInQueue)
	}
	return false, nil
}

func (t *Trib) sayLanded(target, head, request string) error {
	landed, err := t.repo.landings(head, request, 1)
	if err != nil {
		return err
	}
	for _, l := range landed {
		if l.Request == request {
			fmt.Fprintf(t.out, "landed on %s as %s, %s after it was handed over\n", target, short(l.Commit), seconds(l.Waited))
			return nil
		}
	}
	fmt.Fprintf(t.out, "already on %s\n", target)
	return nil
}

func seconds(s float64) string {
	return DurationText(time.Duration(s * float64(time.Second)))
}

// DurationText formats elapsed time at the precision used for checks.
func DurationText(d time.Duration) string { return round(d).String() }

// Waiting counts requests still in the landing queue.
func (q *Queue) Waiting() (n int) {
	for _, r := range q.Requests {
		if r.State != "returned" {
			n++
		}
	}
	return n
}
