package engine

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/config"
)

const (
	// riskTimeout is how long the hook for risk may take.
	riskTimeout = 2 * time.Minute
	// riskGrace is how long work waits for its answer before it is tested without one.
	riskGrace = 10 * time.Second
	// riskRetry is how long trib leaves the hook alone after it failed.
	riskRetry = 5 * time.Minute
	// risksAtOnce is how much work it is asked about in one go.
	risksAtOnce = 100
)

// Risk is what a project's own hook makes of some work.
type Risk struct {
	Level  string `json:"level"`
	Reason string `json:"reason,omitempty"`
	Alone  bool   `json:"alone,omitempty"` // it is tested by itself
}

// risks asks the project's hook for risk about work in line, once for each commit.
// trib doesn't judge the answer, and only waits for it for a moment.
type risks struct {
	done  bell // rings when there is an answer
	began time.Time
	about []string          // the commits that it is being asked about
	found chan riskAnswer   // where that answer comes
	stop  func()            // gives up on it
	again time.Time         // when to ask next, after it failed
	mute  map[string]string // commits that it said nothing about, with the hook's name
	said  string            // the last problem, so that it is only mentioned once
}

type riskAnswer struct {
	adapter.RiskAnswer
	err error
}

// askRisk takes in what the hook said, and asks it about what is new in line.
func (l *lander) askRisk(ctx context.Context, head string, requests []Request) {
	name := ""
	if c, err := l.repo.config(head); err == nil {
		name = c.Hooks[config.RiskHook]
	}
	r := &l.risk
	if name == "" {
		r.drop()
		l.report.Risks = nil
		return
	}
	program := "trib-hook-" + name
	known := map[string]Risk{}
	for _, q := range requests {
		if v, ok := l.report.Risks[q.SHA]; ok {
			known[q.SHA] = v
		}
	}
	maps.DeleteFunc(r.mute, func(sha, by string) bool { return by != name || !contains(requests, sha) })
	select {
	case a := <-r.found:
		problem := ""
		if a.err != nil {
			problem = a.err.Error()
			r.again = time.Now().Add(riskRetry)
		} else {
			for _, w := range a.Work {
				if slices.Contains(r.about, w.Commit) && contains(requests, w.Commit) {
					known[w.Commit] = Risk{Level: oneLine(w.Level, 40), Reason: oneLine(w.Reason, 300), Alone: w.Alone}
				}
			}
			for _, sha := range r.about {
				if _, ok := known[sha]; !ok {
					r.mute[sha] = name
				}
			}
		}
		if problem != "" && problem != r.said && ctx.Err() == nil {
			fmt.Fprintf(l.out, "can't tell how risky work is, so it is tested as usual: %s\n", problem)
		}
		r.said, r.about, r.found = problem, nil, nil
	default:
	}
	l.report.Risks = known
	if r.found != nil || time.Now().Before(r.again) {
		return
	}
	var ask []Request
	for _, q := range requests {
		_, ok := known[q.SHA]
		if _, mute := r.mute[q.SHA]; !ok && !mute && !q.special() && l.report.wants(q) && len(ask) < risksAtOnce {
			ask = append(ask, q)
		}
	}
	if len(ask) == 0 {
		return
	}
	files, err := l.repo.changes(head, ask)
	if err != nil {
		return // whoever needs that says so
	}
	in := adapter.RiskRequest{Version: adapter.Version, Event: config.RiskHook, Repo: path.Base(l.repo.Dir), Branch: l.branch, Head: head}
	for _, q := range ask {
		in.Work = append(in.Work, adapter.RiskWork{Commit: q.SHA, Branch: q.Branch, Title: q.Title, Author: q.Author, Files: append([]string{}, files[q.SHA]...)})
		r.about = append(r.about, q.SHA)
	}
	if r.done == nil {
		r.done = make(bell, 1)
	}
	if r.mute == nil {
		r.mute = map[string]string{}
	}
	ctx, r.stop = context.WithCancel(l.lasting(ctx))
	found, done, repo := make(chan riskAnswer, 1), r.done, l.repo
	r.began, r.found = time.Now(), found
	go func() {
		var a riskAnswer
		a.err = repo.askSlowly(ctx, riskTimeout, program, in, &a.RiskAnswer)
		found <- a
		done.ring()
	}()
}

// wants says whether trib still means to test some work.
func (r *QueueReport) wants(q Request) bool { return verdict(r.Returned, q.id()) == nil }

func (r *risks) drop() {
	if r.stop != nil {
		r.stop()
	}
	r.about, r.found, r.stop = nil, nil, nil
}

// pending says whether some work should wait a little, because its answer may come soon.
func (r *risks) pending(q Request) bool {
	return r.found != nil && time.Since(r.began) < riskGrace && slices.Contains(r.about, q.SHA)
}

func (r Risk) String() string {
	s := "risk: " + r.Level
	if r.Reason != "" {
		s += ", " + r.Reason
	}
	if r.Alone {
		s += " (tested by itself)"
	}
	return s
}

// apart leaves work that is to be tested by itself out of a batch, or returns only that
// if it comes first.
func (r *QueueReport) apart(work []Request) []Request {
	if len(work) < 2 {
		return work
	}
	if r.Risks[work[0].SHA].Alone {
		return work[:1]
	}
	return slices.DeleteFunc(slices.Clone(work), func(q Request) bool { return r.Risks[q.SHA].Alone })
}

// oneLine makes text from outside fit for a line of a report.
func oneLine(s string, most int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}
