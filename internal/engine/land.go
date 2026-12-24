package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Land hands over the current branch, to be merged into the target branch by
// whichever machine runs `trib watch -land`, and waits for the answer. Running it
// again carries on waiting, unless the work was handed back: then it tries again. It
// waits for as long as limit says, or until there is an answer if that is 0.
func (t *Trib) Land(ctx context.Context, target, title string, wait bool, limit, every time.Duration) error {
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
	head, err = t.submit(ctx, head, ref, branch, target, title)
	if err != nil {
		return err
	}
	if !wait {
		fmt.Fprintln(t.out, "not waiting; to see whether it landed, run trib land again")
		return nil
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	return t.await(ctx, target, branch, head, every)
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
		if err := t.repo.readReport(queueRefs+target, &rep); err != nil {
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
	started, said, hinted := time.Now(), "", false
	delay := min(time.Second, every)
	say := func(line string) {
		if line != said {
			fmt.Fprintln(t.out, line)
			said = line
		}
	}
	for {
		if err := t.repo.fetch(ctx, target); err != nil {
			if ctx.Err() == nil {
				say("can't reach " + remoteName + ", trying again")
			}
		} else if done, err := t.answer(ctx, target, branch, request, say, true); done || err != nil {
			return err
		} else if !hinted && time.Since(started) > time.Minute && said == nextInLine {
			fmt.Fprintln(t.out, "still waiting, is trib watch -land running somewhere?")
			hinted = true
		}
		select {
		case <-ctx.Done():
			again := "trib land"
			if strings.HasPrefix(branch, stackPrefix) {
				again += " --stack"
			}
			fmt.Fprintf(t.out, "stopped waiting, but the work is still in line; to go on waiting, run %s again\n", again)
			return ErrWaiting
		case <-time.After(delay):
			delay = min(every, delay*2)
		}
	}
}

const nextInLine = "next in line"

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
		say("your work stays in line, but " + q.Stopped.String())
	case mine.State == "held":
		say("waiting: " + mine.Why)
	case mine.State == "checking":
		line := "checking it merged with " + target
		if detail := q.Worker.progressText(); detail != "" {
			line += ", " + detail
		}
		say(line)
	case ahead > 0:
		line := "waiting behind " + strconv.Itoa(ahead) + " more"
		if detail := q.Worker.progressText(); detail != "" {
			line += ", " + detail
		}
		say(line)
	case q.Worker != nil && q.Worker.State == "quiet":
		say("next in line, worker reports stopped")
	default:
		say(nextInLine)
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
	return round(time.Duration(s * float64(time.Second))).String()
}

// sayQueue prints the work on its way to a branch.
func (t *Trib) sayQueue(q *Queue) {
	if q != nil {
		if q.Worker != nil {
			fmt.Fprintln(t.out, "\n"+q.Worker.summary())
			if q.Worker.Pool != nil {
				fmt.Fprint(t.out, q.Worker.Pool)
			}
			if detail := q.Worker.progressText(); detail != "" {
				fmt.Fprintln(t.out, "  "+detail)
			}
		}
		branches := q.Branches
		for _, r := range q.Requests {
			if r.Stack == nil {
				continue
			}
			branches = slices.DeleteFunc(slices.Clone(branches), func(b Branch) bool {
				return slices.ContainsFunc(r.Stack.Members, func(m StackPull) bool {
					return m.Branch == b.Name && m.SHA == b.SHA && b.Pull != nil && b.Pull.Number == m.PR
				})
			})
		}
		sayBranches(t.out, branches)
	}
	if q == nil || len(q.Requests)+len(q.Landed) == 0 && q.Error == "" && q.Stopped == nil && q.Quarantine == nil && q.Forge == nil {
		return
	}
	fmt.Fprint(t.out, "\nqueue: ")
	if waiting := q.waiting(); waiting > 0 {
		fmt.Fprintf(t.out, "%d waiting to land", waiting)
	} else {
		fmt.Fprint(t.out, "empty")
	}
	if len(q.Landed) > 0 {
		fmt.Fprintf(t.out, ", last landed %s after %s", short(q.Landed[0].Commit), seconds(q.Landed[0].Waited))
	}
	fmt.Fprintln(t.out)
	if q.Error != "" {
		fmt.Fprintf(t.out, "  nothing can land: %s\n", q.Error)
	}
	if s := q.Stopped; s != nil {
		fmt.Fprintf(t.out, "  %s\n  stopped for %s; it starts again by itself once that passes, next try at %s\n",
			s, round(time.Since(s.Since)), s.Next.Local().Format(time.TimeOnly))
	}
	if f := q.Quarantine; f != nil {
		fmt.Fprintf(t.out, "  %s\n", f)
		for _, o := range f.Out {
			fmt.Fprintf(t.out, "  %s (%s) stays there\n           %s\n", o.Title, short(o.Commit), o.Why)
		}
	}
	if s := q.Stacks; s != nil && s.Error != "" {
		fmt.Fprintf(t.out, "  can't ask %s what builds on what: %s\n", s.From, s.Error)
	}
	position, total := 0, q.waiting()
	for _, r := range q.Requests {
		fmt.Fprintf(t.out, "  %-8s %s (%s)\n", r.State, r.Title, r.Branch)
		if r.State != "returned" {
			position++
			fmt.Fprintf(t.out, "           %d of %d, submitted %s ago", position, total, round(max(0, time.Since(r.Time))))
			if r.State == "checking" {
				fmt.Fprintf(t.out, ", checking for %s", round(max(0, time.Since(r.Since))))
			}
			fmt.Fprintln(t.out)
		}
		if s := r.Stack; s != nil {
			fmt.Fprintf(t.out, "           stack approval %s\n", s.Approval)
			for _, m := range s.Members {
				fmt.Fprintf(t.out, "           #%d %s at %s %s\n", m.PR, m.Branch, short(m.SHA), m.URL)
			}
		}
		r.Extent.say(t.out, r.On, r.OnSource)
		if r.Why != "" {
			fmt.Fprintf(t.out, "           %s\n", r.Why)
		}
		if r.Next != "" {
			fmt.Fprintln(t.out, "           "+r.Next)
		}
	}
	t.sayPulls(q)
}

func (q *Queue) waiting() (n int) {
	for _, r := range q.Requests {
		if r.State != "returned" {
			n++
		}
	}
	return n
}
