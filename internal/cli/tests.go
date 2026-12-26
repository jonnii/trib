package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func testsCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var asJSON bool
	repo := repositoryFlags(flags)
	flags.BoolVar(&asJSON, "json", false, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	t, err := repo.reader()
	if err != nil {
		return err
	}
	s, err := t.FreshTests(ctx, repo.ref)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(os.Stdout, s)
	}
	return writeTests(os.Stdout, s, repo.ref, time.Now())
}

func writeTests(wr io.Writer, s engine.TestSummary, ref string, now time.Time) error {
	out := bufio.NewWriter(wr)
	if s.Updated == nil {
		fmt.Fprintf(out, "nothing is known about the tests on %s: no check that trib watch ran there says how they went\nadd tests to a check in trib.yaml, with the path of the JUnit report that it writes\n", ref)
		return out.Flush()
	}
	fmt.Fprintf(out, "%s in %s, last seen %s ago\n", plural(s.Known, "test"), plural(len(s.Checks), "check"), seconds(now.Sub(*s.Updated).Seconds()))
	fmt.Fprintf(out, "in 14 days %d of %s failed on files that also passed", s.Flaky, plural(s.Runs, "run"))
	if s.Wasted > 0 {
		fmt.Fprintf(out, ", which took %s", seconds(s.Wasted))
	}
	fmt.Fprintln(out)
	part := func(title string, tests []engine.TestNews, say func(engine.TestNews) string) {
		if len(tests) == 0 {
			return
		}
		fmt.Fprintf(out, "\n%s\n", title)
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, t := range tests {
			fmt.Fprintf(w, "  %s\t%s\t%s\n", t.Name, t.Check, say(t))
		}
		w.Flush()
	}
	part("fail at random, those that waste the most first", s.Random, func(t engine.TestNews) string {
		said := fmt.Sprintf("%d of %s, which took %s, last %s ago", t.Flaky, plural(t.Runs, "run"), seconds(t.Wasted), seconds(now.Sub(t.Last.Time).Seconds()))
		if t.Last.On != "" {
			said += " on " + t.Last.On
		}
		if t.Last.Branch != "" {
			said += " for " + t.Last.Branch
		}
		if more := t.Failed - t.Flaky; more > 0 {
			said += fmt.Sprintf("; %d more failed for good", more)
		}
		return said
	})
	part("got slower", s.Slower, func(t engine.TestNews) string {
		return fmt.Sprintf("%s lately, %s before", seconds(t.Lately), seconds(t.Usually))
	})
	part("never run", s.Skipped, func(t engine.TestNews) string {
		if t.Why == "" {
			return "skipped"
		}
		return "skipped: " + t.Why
	})
	return out.Flush()
}
