package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"
)

// triesAlone is how often work is tried by itself on the same commit without an answer
// before other work goes first. Without that, whatever keeps trib from an answer about one
// piece of work would keep all of the others from landing too.
const triesAlone = 3

// unanswered is work that trib tried by itself, but can't say whether it can land.
type unanswered struct {
	Base  string    `json:"base"`  // the commit that it was tried on
	Times int       `json:"times"` // since the branch is at that
	Last  time.Time `json:"last"`
	Why   string    `json:"why"`
	Aside time.Time `json:"aside,omitzero"` // when other work began to go first
	// Again says that it was set aside before, and other work has landed since. So trib can
	// land work, and this gets one more try.
	Again bool `json:"again,omitempty"`
}

// noAnswer notes that some work was tried alone and neither landed nor was handed back.
func (l *lander) noAnswer(q Request, head, why string) {
	if l.hotfix != "" || q.special() || l.report.Stopped != nil {
		return
	}
	u := l.report.Unanswered[q.id()]
	if u.Base != head {
		u.Base, u.Times = head, 0
	}
	u.Times, u.Last, u.Why = u.Times+1, time.Now(), why
	l.noteUnanswered(q.id(), &u)
}

func (l *lander) noteUnanswered(id RequestID, u *unanswered) {
	all := maps.Clone(l.report.Unanswered) // copies of the report share the old one
	if all == nil {
		all = map[RequestID]unanswered{}
	}
	if delete(all, id); u != nil {
		all[id] = *u
	}
	l.report.Unanswered = all
}

// countAttempt looks at how a try ended that landed nothing. err is what went wrong, if trib
// didn't get to the end of it. It reports whether something else is tried next because of
// that, so that nothing has to wait.
func (l *lander) countAttempt(ctx context.Context, a *attempt, tried []Request, err error) (goOn bool) {
	if err == nil {
		tried = a.work // without what conflicts
	}
	if ctx.Err() != nil || a.landed || a.gaveWay || len(tried) == 0 {
		return false
	}
	switch why := a.why; {
	case err == nil && why == "" && a.head != a.run.Base:
		return false // the branch moved, so the next try is another one
	case len(tried) == 1:
		if err != nil {
			why = err.Error()
		} else if why == "" {
			why = a.later
		}
		l.noAnswer(tried[0], a.run.Base, why)
		u := l.report.Unanswered[tried[0].id()]
		return u.Times == triesAlone || u.Again
	case err == nil || l.hotfix != "":
		l.batchErrors = 0
	default:
		// One piece of work can be behind that, and is only found by trying fewer.
		if l.batchErrors++; l.batchErrors > 1 {
			fmt.Fprintf(l.out, "%d together got no answer, trying fewer\n", len(tried))
			l.batchErrors = 0
			l.batch.forget()
			l.batch.from, l.batch.failed = a.run.ID, nil
			for _, q := range tried {
				l.batch.suspects = append(l.batch.suspects, q.SHA)
			}
			return true
		}
	}
	return false
}

// setAside leaves out work that was tried again and again without an answer, so that the
// rest goes first. If nothing else is in line, it is tried less and less often.
func (l *lander) setAside(head string, waiting []Request) (left []Request, err error) {
	if l.hotfix != "" {
		return waiting, nil
	}
	aside := map[RequestID]unanswered{}
	for _, q := range waiting {
		u, ok := l.report.Unanswered[q.id()]
		switch {
		case !ok:
		case u.Base != head && !u.Aside.IsZero():
			fmt.Fprintf(l.out, "%s is tried once more, since %s moved on\n", short(q.SHA), l.branch)
			l.noteUnanswered(q.id(), &unanswered{Base: head, Last: u.Last, Why: u.Why, Again: true})
		case u.Base == head && u.Again && u.Times > 0:
			if err := l.refuse(Verdict{Request: q.id(), Time: time.Now(), Why: "trib tried this several times and couldn't tell whether it can land, though other work landed in between: " + u.Why}); err != nil {
				return nil, err
			}
			l.noteUnanswered(q.id(), nil)
			continue
		case u.Base == head && u.Times >= triesAlone:
			aside[q.id()] = u
			continue
		}
		left = append(left, q)
	}
	if len(aside) > 0 && len(l.standing(left)) == 0 {
		for id, u := range aside {
			wait := min(l.every<<min(u.Times-triesAlone, 10), maxRetry)
			if time.Since(u.Last) >= wait {
				delete(aside, id)
			}
		}
		left = slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool {
			_, ok := aside[q.id()]
			return ok || l.report.blocked(q)
		})
	}
	var verdicts []Verdict
	for _, q := range waiting {
		u, ok := aside[q.id()]
		if !ok {
			continue
		}
		if u.Aside.IsZero() {
			u.Aside = time.Now()
			l.noteUnanswered(q.id(), &u)
			fmt.Fprintf(l.out, "%s is set aside after %d tries without an answer: %s\n", short(q.SHA), u.Times, u.Why)
		}
		verdicts = append(verdicts, Verdict{Request: q.id(), Time: u.Aside,
			Why: fmt.Sprintf("trib couldn't tell whether this can land in %d tries on %s, so other work goes first: %s", u.Times, short(head), u.Why)})
	}
	l.report.Aside = verdicts
	return left, nil
}

// available keeps the failure search among work that can actually run.
// A child left in the search while its parent is set aside would be
// tried alone even when that parent became eligible again.
func (l *lander) available(head string, waiting []Request) ([]Request, error) {
	left, err := l.setAside(head, waiting)
	if err != nil {
		return nil, err
	}
	left = l.standing(left)
	l.batch.retain(left)
	return left, nil
}
