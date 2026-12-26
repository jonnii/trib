package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func writeQueue(out io.Writer, q *engine.Queue) {
	if q == nil {
		return
	}
	if q.Worker != nil {
		fmt.Fprintln(out, "\n"+q.Worker.Summary())
		if q.Worker.Pool != nil {
			fmt.Fprint(out, q.Worker.Pool)
		}
		if detail := q.Worker.ProgressText(); detail != "" {
			fmt.Fprintln(out, "  "+detail)
		}
	}
	writeBranches(out, q.Branches, q.Requests)
	if len(q.Requests)+len(q.Landed) == 0 && q.Error == "" && q.Stopped == nil && q.Pause == nil && q.Quarantine == nil && q.Forge == nil {
		return
	}
	fmt.Fprint(out, "\nqueue: ")
	total := q.Waiting()
	if total > 0 {
		fmt.Fprintf(out, "%d waiting to land", total)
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
	if p := q.Pause; p != nil {
		for _, part := range []struct {
			*engine.Paused
			text string
		}{{p.Landing, p.LandingText()}, {p.New, p.NewText()}} {
			if part.Paused != nil {
				fmt.Fprintf(out, "  PAUSED: %s\n  for %s now, until somebody runs trib resume\n", part.text, engine.DurationText(max(0, time.Since(part.Time))))
			}
		}
	}
	if s := q.Stopped; s != nil {
		fmt.Fprintf(out, "  %s\n  stopped for %s; it starts again by itself once that passes, next try at %s\n",
			s, engine.DurationText(time.Since(s.Since)), s.Next.Local().Format(time.TimeOnly))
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
	position := 0
	for _, r := range q.Requests {
		state := r.State
		if state == engine.QueueStateWaiting {
			state = "queued"
		}
		fmt.Fprintf(out, "  %-8s %s (%s)\n", state, r.Title, r.Branch)
		if r.State != engine.QueueStateReturned {
			position++
			fmt.Fprintf(out, "           %d of %d, submitted %s ago", position, total, engine.DurationText(max(0, time.Since(r.Time))))
			if r.State == engine.QueueStateChecking {
				fmt.Fprintf(out, ", checking for %s", engine.DurationText(max(0, time.Since(r.Since))))
			}
			fmt.Fprintln(out)
		}
		if r.First != nil {
			fmt.Fprintf(out, "           %s\n", r.First)
		}
		if s := r.Stack; s != nil {
			fmt.Fprintf(out, "           stack approval %s\n", s.Approval)
			for _, m := range s.Members {
				fmt.Fprintf(out, "           #%d %s at %s %s\n", m.PR, m.Branch, short(m.SHA), m.URL)
			}
		}
		writeExtent(out, r.Extent, r.On, r.OnSource)
		if r.Risk != nil {
			fmt.Fprintf(out, "           %s\n", r.Risk)
		}
		if r.Why != "" {
			fmt.Fprintf(out, "           %s\n", r.Why)
		}
		if r.Way != nil && r.State == engine.QueueStateReturned {
			fmt.Fprintf(out, "           it made way for %s, which was put first\n", r.Way.Branch)
		}
		if r.Next != "" {
			fmt.Fprintln(out, "           "+r.Next)
		}
	}
	if s := q.Forge; s != nil && s.Error != "" {
		fmt.Fprintf(out, "  can't ask %s about pull requests: %s\n", s.From, s.Error)
	}
}
