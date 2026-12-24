package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// keepTimings is how many timings a report carries and a snapshot shows.
const keepTimings = 20

// Timing is how long checks took on one commit. Only checks that ran are in it.
type Timing struct {
	Commit string      `json:"commit"`
	By     string      `json:"by"`   // commit, land, clean, or run for trib run and trib watch
	Time   time.Time   `json:"time"` // when they finished
	Checks []CheckTime `json:"checks"`
}

type CheckTime struct {
	Name    string     `json:"name"`
	State   CheckState `json:"state"` // passed or failed
	Seconds float64    `json:"seconds"`
}

// newest drops all but the first few timings.
func newest(timings []Timing) []Timing {
	return timings[:min(len(timings), keepTimings)]
}

// stageTimings merges timings from several places, newest first, keeping only the
// checks that the stage has now.
func stageTimings(stage Stage, sources ...[]Timing) []Timing {
	var all []Timing
	for _, t := range slices.Concat(sources...) {
		var checks []CheckTime
		for _, c := range t.Checks {
			if slices.Contains(stage.Checks, c.Name) {
				checks = append(checks, c)
			}
		}
		if len(checks) > 0 {
			t.Checks = checks
			all = append(all, t)
		}
	}
	slices.SortStableFunc(all, func(a, b Timing) int { return b.Time.Compare(a.Time) })
	return newest(all)
}

// Times shows how long recent checks took, one column for each check, and how long
// recent work waited to land and when checks were failing.
func (t *Trib) Times(ctx context.Context, branch string) error {
	s, err := t.Snapshot(ctx, branch)
	if err != nil {
		return err
	}
	for _, st := range s.Stages {
		fmt.Fprintln(t.out, st.Name)
		if len(st.Timings) == 0 {
			fmt.Fprintln(t.out, "  no checks have been timed yet")
			continue
		}
		w := tabwriter.NewWriter(t.out, 0, 0, 2, ' ', 0)
		fmt.Fprint(w, "  commit\tfinished\tby")
		for _, c := range st.Checks {
			fmt.Fprintf(w, "\t%s", c.Name)
		}
		fmt.Fprintln(w)
		for _, timing := range st.Timings {
			fmt.Fprintf(w, "  %s\t%s\t%s", short(timing.Commit), timing.Time.Local().Format("2006-01-02 15:04"), timing.By)
			for _, c := range st.Checks {
				fmt.Fprintf(w, "\t%s", timing.cell(c.Name))
			}
			fmt.Fprintln(w)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	for _, st := range s.Stages {
		if err := sayFlaky(t.out, st); err != nil {
			return err
		}
	}
	for _, st := range s.Stages {
		if len(st.Outages) == 0 {
			continue
		}
		fmt.Fprintf(t.out, "%s was broken\n", st.Name)
		w := tabwriter.NewWriter(t.out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "  commit\tnoticed\tlasted\tchecks\tend\twhy")
		for _, o := range st.Outages {
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\t%s\n", short(o.Commit), o.Began.Local().Format("2006-01-02 15:04"),
				seconds(o.lasted().Seconds()), strings.Join(o.Checks, ", "), o.how(), cmp.Or(o.Why, "-"))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if s.Queue == nil || len(s.Queue.Landed) == 0 {
		return nil
	}
	fmt.Fprintln(t.out, "landing")
	w := tabwriter.NewWriter(t.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  commit\tlanded\twaited\ttogether\tbranch")
	for _, l := range s.Queue.Landed {
		fmt.Fprintf(w, "  %s\t%s\t%s\t%d\t%s\n", short(l.Commit), l.Time.Local().Format("2006-01-02 15:04"), seconds(l.Waited), l.Together, l.Branch)
	}
	return w.Flush()
}

func (t Timing) cell(check string) string {
	for _, c := range t.Checks {
		if c.Name == check {
			took := round(time.Duration(c.Seconds * float64(time.Second))).String()
			if c.State == CheckStateFailed {
				took += " failed"
			}
			return took
		}
	}
	return "-"
}
