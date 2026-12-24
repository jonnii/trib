package engine

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"
)

// WriteJSON writes the indented status used by trib status -json.
func (s *Snapshot) WriteJSON(out io.Writer) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(s)
}

// WriteStatus renders a snapshot without fetching or reading the repository.
func (s *Snapshot) WriteStatus(w io.Writer) error {
	if len(s.Commits) == 0 {
		return fmt.Errorf("no commits in snapshot for %s", s.Branch)
	}
	out := bufio.NewWriter(w)
	fmt.Fprintf(out, "%s is at %s %s\n", s.Branch, short(s.Commits[0].SHA), s.Commits[0].Title)
	if len(s.Skipped) > 0 {
		fmt.Fprintln(out, saySkipped("trib watch", s.Skipped))
	}
	for _, st := range s.Stages {
		st.writeStatus(out)
	}
	sayQueue(out, s.Queue)
	return out.Flush()
}

func (st StageSnapshot) writeStatus(out io.Writer) {
	e := st.Environment
	if e != nil {
		fmt.Fprintf(out, "\n%s: ", st.Name)
		e.say(out, st)
	}
	switch {
	case e != nil && st.State == "passed":
		return
	case e != nil:
	case st.Behind == 0:
		fmt.Fprintf(out, "\n%s: up to date, tag at %s\n", st.Name, short(st.Tagged))
		if len(st.Outages) > 0 {
			o := st.Outages[0]
			fmt.Fprintf(out, "  last broken for %s from %s, %s\n",
				seconds(o.lasted().Seconds()), o.Began.Local().Format("2006-01-02 15:04"), o.how())
		}
		st.sayClean(out)
		return
	case st.Tagged == "":
		fmt.Fprintf(out, "\n%s: not verified yet\n", st.Name)
	default:
		fmt.Fprintf(out, "\n%s: tag at %s, %s behind\n", st.Name, short(st.Tagged), commits(st.Behind))
	}
	st.sayClean(out)
	if st.State == "passed" {
		return // everything that got this far
	}
	if st.Waiting != "" {
		fmt.Fprintf(out, "  waiting, because %s\n", st.Waiting)
	}
	switch st.State {
	case "checking":
		fmt.Fprintf(out, "  checking %s now\n", short(st.Target))
	case "failed":
		fmt.Fprintf(out, "  %s failed; trib explain has the output and how to reproduce it\n", short(st.Target))
		if len(st.Outages) > 0 && st.Outages[0].Ended == nil {
			fmt.Fprintf(out, "  broken for %s\n", seconds(st.Outages[0].lasted().Seconds()))
		}
	case "stuck":
		fmt.Fprintf(out, "  can't check %s: %s\n", cmp.Or(short(st.Target), "it"), st.Error)
	case "quiet":
		fmt.Fprintf(out, "  %s was being checked, but nothing has been heard since %s\n",
			short(st.Target), st.Updated.Local().Format(time.DateTime))
	}
	for _, c := range st.Checks {
		switch {
		case c.Evidence != "":
			fmt.Fprintf(out, "  proven   %-12s evidence in %s\n", c.Name, short(c.Evidence))
		case c.State == "waiting":
			fmt.Fprintf(out, "  missing  %s\n", c.Name)
		default:
			fmt.Fprintf(out, "  %-8s %s\n", c.State, c.Name)
		}
	}
	for _, search := range st.Searches {
		answer := search.Answer
		if answer == "" {
			answer = "finding what broke among " + commits(search.Among)
		}
		fmt.Fprintf(out, "  %s: %s\n", search.Check, answer)
		if search.Fix != "" {
			fmt.Fprintf(out, "  %s: %s\n", search.Check, search.Fix)
		}
	}
}

func (s StageSnapshot) sayClean(out io.Writer) {
	if s.Clean != nil {
		fmt.Fprintf(out, "  %s (%s)\n", s.Clean, s.Clean.Time.Local().Format(time.DateTime))
		for _, line := range s.Clean.Broke {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
	for _, name := range s.Short {
		fmt.Fprintf(out, "  %s\n", sayShort(name))
	}
}

// say prints what an environment runs, and what is ready to replace it.
func (e *EnvironmentSnapshot) say(out io.Writer, s StageSnapshot) {
	switch {
	case e.Running == "":
		fmt.Fprint(out, "not known to be running anything")
	case s.State == "passed":
		fmt.Fprintf(out, "running %s, which passed", short(e.Running))
	default:
		fmt.Fprintf(out, "running %s", short(e.Running))
	}
	fmt.Fprintln(out)
	if e.Same != "" {
		fmt.Fprintf(out, "  %s needn't go there, since it only changes files that never need a build\n", short(e.Same))
	}
	if e.Hotfix != nil {
		e.Hotfix.say(out, s.Name)
	}
	if e.Ready != "" && e.Running != "" {
		fmt.Fprintf(out, "  %s passed %s and is %s newer\n", short(e.Ready), e.After, commits(e.Newer))
		if e.Deploys {
			fmt.Fprintf(out, "  see what that would change with trib promote %s\n", s.Name)
		}
	}
	if len(e.Promotions) > 0 {
		if p := e.Promotions[0]; p.Ended == nil || p.State != "done" && time.Since(*p.Ended) < 24*time.Hour {
			fmt.Fprintf(out, "  %s\n", p)
		}
	}
	for _, stray := range e.Strays {
		fmt.Fprintf(out, "  %s\n", stray)
	}
}

// sayQueue prints the work on its way to a branch.
func sayQueue(out io.Writer, q *Queue) {
	if q != nil {
		if q.Worker != nil {
			fmt.Fprintln(out, "\n"+q.Worker.summary())
			if q.Worker.Pool != nil {
				fmt.Fprint(out, q.Worker.Pool)
			}
			if detail := q.Worker.progressText(); detail != "" {
				fmt.Fprintln(out, "  "+detail)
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
		sayBranches(out, branches)
	}
	if q == nil || len(q.Requests)+len(q.Landed) == 0 && q.Error == "" && q.Stopped == nil && q.Quarantine == nil && q.Forge == nil {
		return
	}
	fmt.Fprint(out, "\nqueue: ")
	if waiting := q.waiting(); waiting > 0 {
		fmt.Fprintf(out, "%d waiting to land", waiting)
	} else {
		fmt.Fprint(out, "empty")
	}
	if len(q.Landed) > 0 {
		fmt.Fprintf(out, ", last landed %s after %s", short(q.Landed[0].Commit), seconds(q.Landed[0].Waited))
	}
	fmt.Fprintln(out)
	if q.Error != "" {
		fmt.Fprintf(out, "  nothing can land: %s\n", q.Error)
	}
	if s := q.Stopped; s != nil {
		fmt.Fprintf(out, "  %s\n  stopped for %s; it starts again by itself once that passes, next try at %s\n",
			s, round(time.Since(s.Since)), s.Next.Local().Format(time.TimeOnly))
	}
	if f := q.Quarantine; f != nil {
		fmt.Fprintf(out, "  %s\n", f)
		for _, o := range f.Out {
			fmt.Fprintf(out, "  %s (%s) stays there\n           %s\n", o.Title, short(o.Commit), o.Why)
		}
	}
	if s := q.Stacks; s != nil && s.Error != "" {
		fmt.Fprintf(out, "  can't ask %s what builds on what: %s\n", s.From, s.Error)
	}
	position, total := 0, q.waiting()
	for _, r := range q.Requests {
		fmt.Fprintf(out, "  %-8s %s (%s)\n", r.State, r.Title, r.Branch)
		if r.State != "returned" {
			position++
			fmt.Fprintf(out, "           %d of %d, submitted %s ago", position, total, round(max(0, time.Since(r.Time))))
			if r.State == "checking" {
				fmt.Fprintf(out, ", checking for %s", round(max(0, time.Since(r.Since))))
			}
			fmt.Fprintln(out)
		}
		if s := r.Stack; s != nil {
			fmt.Fprintf(out, "           stack approval %s\n", s.Approval)
			for _, m := range s.Members {
				fmt.Fprintf(out, "           #%d %s at %s %s\n", m.PR, m.Branch, short(m.SHA), m.URL)
			}
		}
		r.Extent.say(out, r.On, r.OnSource)
		if r.Why != "" {
			fmt.Fprintf(out, "           %s\n", r.Why)
		}
		if r.Next != "" {
			fmt.Fprintln(out, "           "+r.Next)
		}
	}
	if s := q.Forge; s != nil && s.Error != "" {
		fmt.Fprintf(out, "  can't ask %s about pull requests: %s\n", s.From, s.Error)
	}
}
