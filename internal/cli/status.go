package cli

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func writeJSON(out io.Writer, value any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func commits(n int) string { return plural(n, "commit") }

func writeStatus(w io.Writer, s *engine.Snapshot) error {
	if len(s.Commits) == 0 {
		return fmt.Errorf("no commits in snapshot for %s", s.Branch)
	}
	out := bufio.NewWriter(w)
	fmt.Fprintf(out, "%s is at %s %s\n", s.Branch, short(s.Commits[0].SHA), s.Commits[0].Title)
	if warning := s.SkippedWarning(); warning != "" {
		fmt.Fprintln(out, warning)
	}
	if s.Queue != nil && s.Queue.Worker != nil && s.Queue.Worker.State == engine.WorkerStateQuiet {
		fmt.Fprintf(out, "STUCK: trib watch hasn't been heard for %s, and nothing lands without it\n", engine.DurationText(time.Since(s.Queue.Worker.Updated)))
	} else {
		writeStuck(out, s.Dials)
	}
	for _, st := range s.Stages {
		writeStage(out, st)
	}
	writeQueue(out, s.Queue)
	return out.Flush()
}

// writeStuck says if work doesn't get through, by the same limits as the page.
func writeStuck(out io.Writer, dials []engine.Dial) {
	for _, d := range dials {
		if !d.Off || d.Value == nil {
			continue
		}
		took := engine.DurationText(time.Duration(*d.Value * float64(time.Second)))
		var said string
		switch d.Name {
		case engine.DialLanding:
			said = "nothing has landed or was handed back for " + took + ", though work is in line"
		case engine.DialReady:
			said = "work has landed for " + took + " without a new version ready to promote"
		case engine.DialWait, engine.DialChecks, engine.DialFirst:
			continue // slow, but not stuck
		}
		if d.Why != "" {
			said += ". " + d.Why
		}
		fmt.Fprintf(out, "STUCK: %s\n", said)
	}
}

func writeStage(out io.Writer, st engine.StageSnapshot) {
	e := st.Environment
	if e != nil {
		fmt.Fprintf(out, "\n%s: ", st.Name)
		writeEnvironment(out, st)
	}
	switch {
	case e != nil && st.State == engine.StageStatePassed:
		return
	case e != nil:
	case st.Behind == 0:
		fmt.Fprintf(out, "\n%s: up to date, tag at %s\n", st.Name, short(st.Tagged))
		if len(st.Outages) > 0 {
			o := st.Outages[0]
			fmt.Fprintf(out, "  last broken for %s from %s, %s\n",
				o.DurationText(), o.Began.Local().Format("2006-01-02 15:04"), o.Resolution())
		}
		writeClean(out, st)
		return
	case st.Tagged == "":
		fmt.Fprintf(out, "\n%s: not verified yet\n", st.Name)
	default:
		fmt.Fprintf(out, "\n%s: tag at %s, %s behind\n", st.Name, short(st.Tagged), commits(st.Behind))
	}
	writeClean(out, st)
	if st.Waiting != "" && st.State != engine.StageStatePassed {
		fmt.Fprintf(out, "  waiting, because %s\n", st.Waiting)
	}
	switch st.State {
	case engine.StageStatePassed:
		return
	case engine.StageStateWaiting: // The reason, if known, was printed above.
	case engine.StageStateChecking:
		fmt.Fprintf(out, "  checking %s now\n", short(st.Target))
	case engine.StageStateFailed:
		fmt.Fprintf(out, "  %s failed; trib explain has the output and how to reproduce it\n", short(st.Target))
		if len(st.Outages) > 0 && st.Outages[0].Ended == nil {
			fmt.Fprintf(out, "  broken for %s\n", st.Outages[0].DurationText())
		}
	case engine.StageStateStuck:
		fmt.Fprintf(out, "  can't check %s: %s\n", cmp.Or(short(st.Target), "it"), st.Error)
	case engine.StageStateQuiet:
		fmt.Fprintf(out, "  %s was being checked, but nothing has been heard since %s\n",
			short(st.Target), st.Updated.Local().Format(time.DateTime))
	}
	for _, c := range st.Checks {
		switch {
		case c.Evidence != "":
			fmt.Fprintf(out, "  proven   %-12s evidence in %s\n", c.Name, short(c.Evidence))
		case c.State == engine.CheckStateWaiting:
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

func writeClean(out io.Writer, s engine.StageSnapshot) {
	if s.Clean != nil {
		fmt.Fprintf(out, "  %s (%s)\n", s.Clean, s.Clean.Time.Local().Format(time.DateTime))
		for _, line := range s.Clean.Broke {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
	for _, name := range s.Short {
		fmt.Fprintf(out, "  %s\n", engine.ShortCheckWarning(name))
	}
}

// writeEnvironment prints what an environment runs, and what is ready to replace it.
func writeEnvironment(out io.Writer, s engine.StageSnapshot) {
	e := s.Environment
	switch {
	case e.Running == "":
		fmt.Fprint(out, "not known to be running anything")
	case s.State == engine.StageStatePassed:
		fmt.Fprintf(out, "running %s, which passed", short(e.Running))
	default:
		fmt.Fprintf(out, "running %s", short(e.Running))
	}
	fmt.Fprintln(out)
	if e.Same != "" {
		fmt.Fprintf(out, "  %s needn't go there, since it only changes files that never need a build\n", short(e.Same))
	}
	if e.Hotfix != nil {
		writeHotfixes(out, s.Name, e.Hotfix)
	}
	if e.Ready != "" && e.Running != "" {
		fmt.Fprintf(out, "  %s passed %s and is %s newer\n", short(e.Ready), e.After, commits(e.Newer))
		if e.Refused != "" {
			fmt.Fprintf(out, "  it can't be promoted: %s\n", e.Refused)
		} else if e.Deploys {
			fmt.Fprintf(out, "  see what that would change with trib promote %s\n", s.Name)
		}
	}
	if len(e.Promotions) > 0 {
		if p := e.Promotions[0]; p.Ended == nil || p.State != engine.PromotionStateDone && time.Since(*p.Ended) < 24*time.Hour {
			fmt.Fprintf(out, "  %s\n", p)
		}
	}
	for _, stray := range e.Strays {
		fmt.Fprintf(out, "  %s\n", stray)
	}
}
