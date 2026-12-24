package engine

import (
	"fmt"
	"io"
	"slices"
	"time"
)

// SkippedWarning describes settings that the watcher did not recognize.
func (s *Snapshot) SkippedWarning() string {
	if len(s.Skipped) == 0 {
		return ""
	}
	return saySkipped("trib watch", s.Skipped)
}

// WriteStatus prints the work on its way to a branch.
func (q *Queue) WriteStatus(out io.Writer) {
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
		if r.Risk != nil {
			fmt.Fprintf(out, "           %s\n", r.Risk)
		}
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
