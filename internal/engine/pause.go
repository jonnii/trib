package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// A person can pause a branch's queue in two ways, each by itself. While landing is paused,
// trib leaves the branch as it is: nothing lands, and it reverts and quarantines nothing.
// Checks that run already finish, so that what passes can land right after. While new work
// is refused, what is in line goes on.
//
// The pause is a branch of its own that people push, and not in what trib watch reports, so
// it also counts while that isn't running. Hotfixes land on branches of their own, which
// nobody can pause, so they still get to production. Main gets them once landing goes on.

// ErrNotTaken means that a person has paused handing over work.
const ErrNotTaken RejectionError = "the work wasn't handed over"

// longestWhy is how much of a reason everybody gets to see.
const longestWhy = 300

// pausing is what a watcher says that looks for pauses.
const pausing = "pauses"

// pauseTrailer has a QueuePause, on the commit that the pause branch points to.
const pauseTrailer = "Trib-Pause"

// What an event is about.
const (
	pausedLanding = "landing"
	pausedNew     = "new"
)

// QueuePause is what a person has paused.
type QueuePause struct {
	Landing *Paused `json:"landing,omitempty"`
	New     *Paused `json:"new,omitempty"` // handing over work
	// Lifted is who resumed something last.
	Lifted *Paused `json:"lifted,omitempty"`

	id string // the commit that says so
}

// Paused is who paused something, or resumed it.
type Paused struct {
	By   string    `json:"by"`
	Why  string    `json:"why,omitempty"`
	Time time.Time `json:"time"`
}

func (p *Paused) say(what string) string {
	if p.Why != "" {
		what += ": " + p.Why
	}
	return p.By + " " + what
}

// LandingText says who paused landing, or is empty.
func (p *QueuePause) LandingText() string {
	if !p.landing() {
		return ""
	}
	return p.Landing.say("paused landing")
}

// NewText says who has new work refused, or is empty.
func (p *QueuePause) NewText() string {
	if !p.refuses() {
		return ""
	}
	return p.New.say("paused handing over work")
}

func (p *QueuePause) landing() bool { return p != nil && p.Landing != nil }
func (p *QueuePause) refuses() bool { return p != nil && p.New != nil }
func (p *QueuePause) any() bool     { return p.landing() || p.refuses() }

// closedTo holds work that was handed over although nobody should, which takes an older trib
// or bad timing. It goes on by itself later. A hotfix that main lacks isn't new work.
func (p *QueuePause) closedTo(q Request) *Verdict {
	if !p.refuses() || q.special() || !q.Time.After(p.New.Time) {
		return nil
	}
	return &Verdict{Why: p.NewText() + ". This came after that, so it waits until trib resume"}
}

// pause reads what is paused for a branch. It is nil if nobody ever paused anything.
func (r Repo) pause(target string) (*QueuePause, error) {
	ref := protocol.Branches + protocol.PauseBranch(target)
	out, err := r.git("for-each-ref", "--format=%(refname)%00%(objectname)%00%(committerdate:iso-strict)%00%(contents:body)%01", ref)
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(out, "\x01") {
		f := strings.SplitN(strings.TrimPrefix(entry, "\n"), "\x00", 4)
		if len(f) != 4 || f[0] != ref {
			continue
		}
		p := &QueuePause{}
		text := said(f[3], pauseTrailer)
		if len(text) == 0 || json.Unmarshal([]byte(text[0]), p) != nil {
			// Whoever wrote that wanted something, and stopping does the least harm.
			when, _ := time.Parse(time.RFC3339, f[2])
			p = &QueuePause{Landing: &Paused{By: "somebody", Why: "this trib can't read what " + protocol.PauseBranch(target) + " says", Time: when}}
		}
		p.id = f[1]
		return p, nil
	}
	return nil, nil
}

// paused reads what is paused, puts it in the report, and says whether landing is.
func (l *lander) paused(ctx context.Context) (bool, error) {
	if l.hotfix != "" {
		return false, nil
	}
	p, err := l.repo.pause(l.branch)
	if err != nil {
		return false, err
	}
	if was, now := l.report.Pause.LandingText(), p.LandingText(); now != was {
		fmt.Fprintln(l.out, cmp.Or(now, "landing goes on"))
	}
	l.report.Pause = p
	if p != nil && !p.any() && l.lifted != p.id {
		l.lifted = p.id // the remote may not let it do this, so it only tries once
		ref := git.Branch(protocol.PauseBranch(l.branch))
		if err := l.repo.commands().Push(ctx, remoteName, git.Transaction{{Ref: ref, Old: p.id}}); err != nil {
			fmt.Fprintf(l.out, "could not delete %s: %v\n", protocol.PauseBranch(l.branch), err)
		}
	}
	return p.landing(), nil
}

// pausedSince says whether landing is paused now that the remote has the pause branch at id,
// which can be newer than what was last fetched.
func (l *lander) pausedSince(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	p, err := l.repo.pause(l.branch)
	if err == nil && (p == nil || p.id != id) {
		name := protocol.PauseBranch(l.branch)
		if err = l.repo.fetchRefs(ctx, mirrorFetchArgs([]string{"+refs/heads/" + name + ":" + protocol.Branches + name})); err == nil {
			p, err = l.repo.pause(l.branch)
		}
	}
	if err != nil || !p.landing() {
		return false, err
	}
	l.unlanded = p.LandingText()
	return true, nil
}

// rest does what is left while landing is paused. Groups that run already go on until they
// have an answer, and work that conflicts with the branch goes back.
func (l *lander) rest(head string, waiting []Request) error {
	if l.groups != nil && len(l.groups.running) > 0 {
		if err := l.groups.takeAnswers(head, waiting); err != nil {
			return err
		}
		l.groups.tell()
	}
	return l.refuseConflicts(head, waiting, nil)
}

// takesNew returns an error if a person has new work refused.
func (t *Trib) takesNew(target string) error {
	p, err := t.repo.pause(target)
	if err != nil || !p.refuses() {
		return err
	}
	return fmt.Errorf("%w: %s\nyour commits stay on this branch; go on with other work, and run trib land again once trib status doesn't say that any more", ErrNotTaken, p.NewText())
}

// PauseOptions says what to pause or resume, and for whom.
type PauseOptions struct {
	Landing, New bool
	By, Why      string
}

// Pause stops the queue of a branch until somebody resumes it.
func (t *Trib) Pause(ctx context.Context, target string, opts PauseOptions) error {
	return t.changePause(ctx, target, func(p *QueuePause, by *Paused) bool {
		change := false
		for _, part := range []struct {
			wanted      bool
			now         **Paused
			what, means string
		}{
			{opts.Landing, &p.Landing, "landing on " + target, "checks that run already finish, and hotfixes still get to where they are for"},
			{opts.New, &p.New, "handing over work for " + target, "what is in line goes on"},
		} {
			switch was := *part.now; {
			case !part.wanted:
			case was != nil:
				why := ""
				if was.Why != "" {
					why = ": " + was.Why
				}
				fmt.Fprintf(t.out, "%s was paused already, by %s %s ago%s\n", part.what, was.By, DurationText(max(0, time.Since(was.Time))), why)
			default:
				*part.now, change = by, true
				fmt.Fprintf(t.out, "pausing %s; %s\n", part.what, part.means)
			}
		}
		return change
	}, opts)
}

// Resume ends a pause.
func (t *Trib) Resume(ctx context.Context, target string, opts PauseOptions) error {
	return t.changePause(ctx, target, func(p *QueuePause, by *Paused) bool {
		change := false
		for _, part := range []struct {
			wanted bool
			now    **Paused
			what   string
		}{
			{opts.Landing, &p.Landing, "landing on " + target},
			{opts.New, &p.New, "handing over work for " + target},
		} {
			if was := *part.now; part.wanted && was != nil {
				*part.now, p.Lifted, change = nil, by, true
				fmt.Fprintf(t.out, "resuming %s, which %s paused %s ago\n", part.what, was.By, DurationText(max(0, time.Since(was.Time))))
			}
		}
		if !change {
			fmt.Fprintln(t.out, "that isn't paused")
		}
		return change
	}, opts)
}

// changePause pushes what change makes of the pause. If somebody else was faster, it starts
// over with what they left.
func (t *Trib) changePause(ctx context.Context, target string, change func(p *QueuePause, by *Paused) bool, opts PauseOptions) error {
	if isHotfixBranch(target) {
		return errors.New("hotfixes can't be paused")
	}
	for try := 1; ; try++ {
		ref, shared, err := t.sync(ctx, target)
		if err != nil {
			return err
		}
		if !shared {
			return fmt.Errorf("pausing needs a remote named %s", remoteName)
		}
		w, err := t.repo.readWorker(target)
		if err != nil {
			return err
		}
		if err := heedsPauses(w, target); err != nil {
			return err
		}
		p, err := t.repo.pause(target)
		if err != nil {
			return err
		}
		old := ""
		if p == nil {
			p = &QueuePause{}
		} else {
			old = p.id
		}
		if !change(p, &Paused{By: t.asker(opts.By), Why: oneLine(opts.Why, longestWhy), Time: time.Now().Truncate(time.Second)}) {
			return nil
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		head, err := t.repo.commit(ref)
		if err != nil {
			return err
		}
		title := "Resume " + target
		if p.any() {
			title = "Pause " + target
		}
		id, err := t.repo.emptyCommit(ctx, head, t.by.message(title+"\n\n"+pauseTrailer+": "+string(data)+"\n"))
		if err != nil {
			return err
		}
		err = t.repo.commands().Push(ctx, remoteName, git.Transaction{{Ref: git.Branch(protocol.PauseBranch(target)), Old: old, New: id}})
		if err == nil {
			t.sayPause(p, w)
			return nil
		}
		if try == 3 || !strings.Contains(err.Error(), "stale info") {
			return err
		}
		fmt.Fprintln(t.out, "somebody else changed that in the meantime, trying again")
	}
}

// heedsPauses returns an error if trib watch wouldn't do what a pause says.
func heedsPauses(w Worker, target string) error {
	switch {
	case w.OnlyChecks:
		return fmt.Errorf("trib watch doesn't land anything on %s, so there is nothing to pause", target)
	case !slices.Contains(w.Capabilities, pausing):
		return fmt.Errorf("the trib watch that lands work on %s doesn't know pauses, so it would go on; it needs a newer version", target)
	}
	return nil
}

func (t *Trib) sayPause(p *QueuePause, w Worker) {
	if p.any() {
		fmt.Fprintln(t.out, "done; it stays so until somebody runs trib resume")
	} else {
		fmt.Fprintln(t.out, "done; nothing is paused any more")
	}
	if w.State == WorkerStateQuiet {
		fmt.Fprintln(t.out, "trib watch hasn't been heard of lately, and does this once it runs again")
	}
}

// asker is who asks for something: a name that was given, or whoever this machine is set up for.
func (t *Trib) asker(name string) string {
	if by := cmp.Or(oneLine(name, longestWhy), t.by.Person); by != "" {
		return by
	}
	own, _ := t.repo.git("config", "user.name")
	return cmp.Or(oneLine(own, longestWhy), "somebody")
}
