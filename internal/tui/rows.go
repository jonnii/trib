package tui

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

// Headers have no id. The others use stable identities, independent of position.
type line struct {
	id, state, title, hint string
	since                  time.Time
	info                   []string
}

func short(sha string) string { return cmp.Or(sha[:min(8, len(sha))], "unknown") }

func overview(s *engine.Snapshot) []line {
	var lines []line
	add := func(name string, items []line) {
		label := fmt.Sprintf("%s  %d", name, len(items))
		if len(items) == 0 {
			label = name + "  ·  empty"
		}
		lines = append(lines, line{title: label})
		lines = append(lines, items...)
	}
	q := s.Queue
	if q != nil {
		var queue, returned []line
		total := q.Waiting()
		for _, r := range q.Requests {
			l := request(r)
			if r.State == engine.QueueStateReturned {
				returned = append(returned, l)
				continue
			}
			l.info = append(l.info, fmt.Sprintf("Position  %d of %d", len(queue)+1, total))
			if r.State == engine.QueueStateChecking && q.Worker != nil {
				l.checks("WATCHER · LANDING CHECKS", q.Worker.Checks)
				for _, check := range q.Worker.Checks {
					if check.State == engine.CheckStateRunning {
						l.hint = "watcher · " + check.Name
						break
					}
				}
			}
			queue = append(queue, l)
		}
		add("QUEUE", queue)
		if len(returned) > 0 {
			add("HANDED BACK", returned)
		}
	}

	var stages []line
	for _, st := range s.Stages {
		stages = append(stages, stage(st))
	}
	if len(stages) > 0 {
		add("STAGES", stages)
	}

	if q != nil && q.Worker != nil && q.Worker.Pool != nil {
		var workers []line
		for _, w := range q.Worker.Pool.Workers {
			l := line{id: "worker/" + w.Name, title: w.Name, state: "idle"}
			l.info = []string{fmt.Sprintf("%d of %d slots in use", len(w.Jobs), w.Most), string(w.On)}
			var running []string
			for _, j := range w.Jobs {
				if l.since.IsZero() {
					l.since = j.Since
				}
				l.state = "busy"
				running = append(running, string(j.Check))
				l.info = append(l.info, fmt.Sprintf("%s / %s  %s", j.Kind, j.Check, short(j.Commit)))
			}
			l.hint = strings.Join(running, ", ")
			workers = append(workers, l)
		}
		if len(workers) > 0 {
			add("WORKERS", workers)
		}
	}
	if q != nil && len(q.Branches) > 0 {
		var branches []line
		for _, b := range q.Branches {
			l := line{id: "branch/" + b.Name, state: b.State, title: b.Title, hint: b.Author, since: b.Time,
				info: []string{b.Name, b.Author + "  ·  " + short(b.SHA)}}
			l.work(b.On, b.Pull, b.Passed)
			branches = append(branches, l)
		}
		add("BRANCHES", branches)
	}
	var commits []line
	for _, c := range s.Commits[:min(20, len(s.Commits))] {
		l := line{id: "commit/" + c.SHA, state: short(c.SHA), title: c.Title, hint: c.Author, since: c.Time,
			info: []string{c.Author, c.Branch, c.SHA}}
		if c.Waited > 0 {
			l.info = append(l.info, fmt.Sprintf("Landed after %.0fs in line", c.Waited))
		}
		commits = append(commits, l)
	}
	if len(commits) > 0 {
		add("RECENT COMMITS", commits)
	}
	return lines
}

func request(r engine.Request) line {
	l := line{id: "request/" + r.Branch, state: string(r.State), title: r.Title, hint: cmp.Or(r.Why, r.Author), since: r.Since,
		info: []string{r.Branch, r.Author + "  ·  " + short(r.SHA)}}
	if r.State == engine.QueueStateWaiting {
		l.state = "queued"
	}
	if r.State == engine.QueueStateHeld && r.Pull != nil && r.Pull.State == "review" {
		l.hint = fmt.Sprintf("#%d needs approval", r.Pull.Number)
	}
	if r.First != nil {
		l.hint = "priority · " + l.hint
		l.info = append(l.info, r.First.String())
	}
	l.work(r.On, r.Pull, r.Passed)
	l.info = append(l.info, r.Why, r.Next)
	if r.Why == "" && len(r.Checks) > 0 {
		l.info = append(l.info, "Failed  "+strings.Join(r.Checks, ", "))
	}
	if r.Log != "" {
		l.info = append(l.info, "\n"+r.Log)
	}
	return l
}

func (l *line) work(on string, pull *engine.Pull, passed []string) {
	if on != "" {
		l.info = append(l.info, "Builds on "+on)
	}
	if pull != nil {
		l.info = append(l.info, fmt.Sprintf("PR #%d  ·  %s", pull.Number, pull.State))
	}
	if len(passed) > 0 {
		l.info = append(l.info, "Passed  "+strings.Join(passed, ", "))
	}
}

func stage(st engine.StageSnapshot) line {
	l := line{id: "stage/" + st.Name, state: string(st.State), title: st.Name, hint: short(cmp.Or(st.Target, st.Tagged)),
		info: []string{st.Error, st.Waiting, "Last pass  " + short(st.Tagged)}}
	if st.Target != "" {
		l.info = append(l.info, "Target     "+short(st.Target))
	}
	if st.State == engine.StageStatePassed {
		l.hint = short(st.Tagged)
	}
	if e := st.Environment; e != nil {
		l.hint = "running " + short(e.Running)
		if e.Behind > 0 {
			l.hint += fmt.Sprintf(" · %d behind", e.Behind)
		}
		l.info = append(l.info, l.hint)
		if e.Ready != "" {
			l.info = append(l.info, "Candidate  "+short(e.Ready), e.Refused)
			if e.Refused != "" {
				l.hint += " · blocked"
			} else {
				l.hint += " · candidate"
			}
		}
	} else if st.Behind > 0 {
		l.hint += fmt.Sprintf(" · tag %d behind", st.Behind)
	}
	for _, search := range st.Searches {
		l.info = append(l.info, cmp.Or(search.Answer, fmt.Sprintf("Looking for the cause among %d commits", search.Among)), search.Fix)
	}
	l.checks("CHECKS", st.Checks)
	return l
}

func (l *line) checks(title string, checks []engine.CheckStatus) {
	if len(checks) == 0 {
		return
	}
	l.info = append(l.info, "\n"+title)
	for _, c := range checks {
		state := string(c.State)
		if c.Reused || c.Evidence != "" {
			state = "reused"
		}
		if l.since.IsZero() && c.State == engine.CheckStateRunning && c.Started != nil {
			l.since = *c.Started
		}
		l.info = append(l.info, fmt.Sprintf("%-9s %s", state, c.Name))
	}
}
