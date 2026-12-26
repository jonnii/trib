package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func bottlenecksCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var options engine.BottleneckOptions
	var asJSON, local bool
	var since time.Duration
	ref := flags.String("ref", "main", "")
	flags.IntVar(&options.Runs, "n", 100, "")
	flags.DurationVar(&since, "since", 0, "")
	flags.BoolVar(&asJSON, "json", false, "")
	flags.BoolVar(&local, "local", false, "")
	flags.Func("if", "", func(s string) error {
		q, err := parseWhatIf(s)
		options.If = append(options.If, q)
		return err
	})
	if err := parse(flags, args); err != nil {
		return err
	}
	if options.Runs < 1 {
		return errors.New("-n has to be at least 1")
	}
	if since < 0 {
		return errors.New("-since can't be less than zero")
	}
	if since > 0 {
		options.From = time.Now().Add(-since)
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: local})
	if err != nil {
		return err
	}
	b, err := t.Bottlenecks(ctx, *ref, options)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(os.Stdout, b)
	}
	return writeBottlenecks(os.Stdout, b, *ref)
}

// parseWhatIf reads a check, or a pattern for several, and the time or part that it would take.
func parseWhatIf(s string) (q engine.WhatIf, err error) {
	name, value, ok := strings.Cut(s, "=")
	q.Check = name
	if part, isPart := strings.CutSuffix(value, "%"); isPart && name != "" {
		var percent float64
		if percent, err = strconv.ParseFloat(part, 64); err == nil && percent >= 0 && percent <= 1000 {
			q.Part = percent / 100
			return q, nil
		}
	} else if q.Takes, err = time.ParseDuration(value); err == nil && q.Takes > 0 {
		if ok && name != "" {
			return q, nil
		}
	}
	return q, errors.New("needs a check and what it would take, such as test=30s or test=50%")
}

// about is a time without more digits than it is worth.
func about(s float64) string {
	d := time.Duration(s * float64(time.Second))
	if d < 10*time.Second {
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func orDash(s float64) string {
	if s == 0 {
		return "-"
	}
	return about(s)
}

func percent(part, whole float64) string {
	if whole == 0 {
		return "0%"
	}
	return fmt.Sprintf("%.0f%%", part/whole*100)
}

func writeBottlenecks(wr io.Writer, b *engine.Bottlenecks, branch string) error {
	out := bufio.NewWriter(wr)
	if b.Runs == 0 {
		fmt.Fprintf(out, "no landing run on %s has ended in that time, as far as the events go back\n", branch)
		return out.Flush()
	}
	fmt.Fprintf(out, "%s, %s from %s to %s%s\n", branch, count(b.Runs, "landing run"), b.From.Local().Format(timingLayout),
		b.To.Local().Format(timingLayout), map[bool]string{true: "; -n looks at more"}[b.More])
	if a := b.Assembly; a != nil {
		if a.Changes > 0 {
			fmt.Fprintf(out, "\n%s in %s, mean %.1f, median %.1f, largest %d\n", count(a.Changes, "change"), countBatches(a.Batches), a.MeanSize, a.MedianSize, a.Largest)
			fmt.Fprintf(out, "  time to land p50 %s, p95 %s, max %s\n", about(a.P50), about(a.P95), about(a.Max))
			fmt.Fprintf(out, "  %.1f worker seconds per landed change (completed checks)\n", a.WorkerPerChange)
		}
		if a.Ahead > 0 {
			fmt.Fprintf(out, "  %d of %d predictions used (%s), up to %s of verification overlapped\n", a.Hits, a.Ahead, percent(float64(a.Hits), float64(a.Ahead)), about(a.Overlap))
			fmt.Fprintf(out, "  %d discarded, %.1f worker seconds in completed checks\n", a.Discarded, a.DiscardedSeconds)
		}
	}
	if err := writeLandingShare(out, b.Landing); err != nil {
		return err
	}
	if err := writeShorter(out, b); err != nil {
		return err
	}
	if err := writeCheckCosts(out, b.Checks); err != nil {
		return err
	}
	return out.Flush()
}

func countBatches(n int) string {
	if n == 1 {
		return "1 batch"
	}
	return fmt.Sprintf("%d batches", n)
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprint(n, " ", what)
}

func writeLandingShare(out io.Writer, l *engine.LandingShare) error {
	if l == nil {
		fmt.Fprintln(out, "\nnothing landed that was handed over in that time")
		return nil
	}
	fmt.Fprintf(out, "\n%s took %s to land on average, usually %s, and one in ten over %s\n", count(l.Changes, "change"), about(l.Mean), about(l.Usual), about(l.Slow))
	type part struct {
		name string
		took float64
	}
	parts := []part{
		{"its own checks", l.Checks},
		{"checks again after they had passed", l.Again},
		{"passed, but trib was busy", l.Idle},
		{"in line behind other work", l.Line},
		{"runs with it that failed", l.Failed},
		{"runs with it that were given up", l.Stopped},
		{"held for a person or other work", l.Held},
	}
	slices.SortStableFunc(parts, func(a, b part) int { return cmp.Compare(b.took, a.took) })
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, p := range parts {
		if p.took >= .05 {
			fmt.Fprintf(w, "  %s\t%s\t%s\n", p.name, about(p.took), percent(p.took, l.Mean))
		}
	}
	return w.Flush()
}

func writeShorter(out io.Writer, b *engine.Bottlenecks) error {
	var ended []string
	for _, e := range []struct{ state, text string }{{engine.RunFailed, "failed"}, {engine.RunSplit, "failed and were split"}, {engine.RunStopped, "stopped the line"},
		{engine.RunPostponed, "had to be tried again"}, {engine.RunInterrupted, "were interrupted"}} {
		if n := b.Ended[e.state]; n > 0 {
			ended = append(ended, fmt.Sprint(n, " ", e.text))
		}
	}
	if b.Reused > 0 {
		ended = append(ended, fmt.Sprint(b.Reused, " landed work without running a check"))
	}
	c := b.Checking
	if c == nil {
		fmt.Fprintln(out, "\nno run that passed had to run a check")
	} else {
		fmt.Fprintf(out, "\n%s passed their checks in %s on average, of which the longest check took %s\n", count(c.Runs, "run"), about(c.Mean), about(c.Longest))
	}
	if len(ended) > 0 {
		fmt.Fprintf(out, "  the others: %s\n", strings.Join(ended, ", "))
	}
	if c == nil {
		return nil
	}
	if a := b.Asked; a != nil {
		saves := c.Mean - a.Mean
		verb := "shorter"
		if saves < 0 {
			saves, verb = -saves, "longer"
		}
		fmt.Fprintf(out, "  with what you asked about, they would take %s, %s (%s) %s\n", about(a.Mean), about(saves), percent(saves, c.Mean), verb)
	}
	if len(b.Shorter) == 0 {
		return nil
	}
	fmt.Fprintln(out, "\nwhat would make those runs shorter, each by itself, and by how much at least")
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, s := range b.Shorter {
		what := map[engine.ShorterKind]string{
			engine.ShorterCheck: s.Check + " in half the time",
			engine.ShorterPlace: "one more check at the same time, on another machine",
			engine.ShorterReady: "never waiting for a worker that has to start or is busy with other work",
			engine.ShorterAlone: "checks as fast as in the clean run, which has them one at a time",
		}[s.Kind]
		fmt.Fprintf(w, "  %s\t%s\t%s\n", what, about(s.Seconds), percent(s.Seconds, c.Mean))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if b.Asked == nil {
		fmt.Fprintln(out, "  try others with -if, such as -if 'test*=50%' -if lint=10s")
	}
	return nil
}

func writeCheckCosts(out io.Writer, checks []engine.CheckCost) error {
	total := 0.0
	for _, c := range checks {
		total += c.Total
	}
	if total == 0 {
		return nil
	}
	fmt.Fprintf(out, "\nchecks ran for %s in all, for landing work and after that\n", about(total))
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  stage\tcheck\ttotal\tshare\tran\tfailed\tflaky\treused\tusual\t1 in 10 over\tat commit\tclean")
	var drifted []string
	for _, c := range checks {
		if c.Ran == 0 {
			continue
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\t%s\t%s\t%s\n", c.Stage, c.Check, about(c.Total), percent(c.Total, total),
			c.Ran, c.Failed, c.Flaky, c.Reused, orDash(c.Usual), orDash(c.Slow), orDash(c.Commit), orDash(c.Clean))
		if c.Before > 0 {
			drifted = append(drifted, fmt.Sprintf("  %s\t%s\t%s", c.Check, about(c.Before), about(c.Since)))
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(drifted) == 0 {
		return nil
	}
	fmt.Fprintln(out, "\nchecks whose usual time changed between the older and the newer half of their runs")
	w = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "  check\tbefore\tsince\n%s\n", strings.Join(drifted, "\n"))
	return w.Flush()
}
