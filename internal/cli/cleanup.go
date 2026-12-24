package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func cleanupCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	ref := flags.String("ref", "main", "")
	dry := flags.Bool("dry-run", false, "")
	asJSON := flags.Bool("json", false, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	if !*dry {
		return errors.New("trib watch -land deletes branches that landed, by itself; to see which, run trib cleanup -dry-run")
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU()})
	if err != nil {
		return err
	}
	p, err := t.PreviewCleanup(ctx, *ref)
	if err != nil {
		return err
	}
	return writeCleanup(os.Stdout, p, *ref, *asJSON, time.Now())
}

func writeCleanup(out io.Writer, p *engine.CleanupPreview, ref string, asJSON bool, now time.Time) error {
	if asJSON {
		return json.NewEncoder(out).Encode(p)
	}
	w := bufio.NewWriter(out)
	after := tidyDuration(p.After)
	if p.Off {
		fmt.Fprintf(w, "Cleanup is off in trib.yaml, so trib deletes no branches. With cleanup: %s it would do this.\n", after)
	} else {
		fmt.Fprintf(w, "trib watch -land deletes a branch %s after its work landed on %s. This only shows which.\n", after, ref)
	}
	if p.Problem != "" {
		fmt.Fprintf(w, "Some of these may stay: %s\nWhile trib watch can't tell either, it deletes nothing.\n", p.Problem)
	}
	var due, later, kept []engine.LandedBranch
	width := 0
	for _, b := range p.Branches {
		width = max(width, len(b.Branch))
		switch {
		case b.Kept != "":
			kept = append(kept, b)
		case b.Due.After(now):
			later = append(later, b)
		default:
			due = append(due, b)
		}
	}
	slices.SortStableFunc(later, func(a, b engine.LandedBranch) int { return a.Due.Compare(*b.Due) })
	list := func(title string, all []engine.LandedBranch, about func(engine.LandedBranch) string) {
		if len(all) == 0 {
			return
		}
		fmt.Fprintf(w, "\n%s (%d)\n", title, len(all))
		for _, b := range all {
			fmt.Fprintf(w, "  %-*s  %s", width, b.Branch, short(b.Commit))
			if more := about(b); more != "" {
				fmt.Fprintf(w, "  %s", more)
			}
			fmt.Fprintln(w)
		}
	}
	list("Due now", due, func(engine.LandedBranch) string { return "" })
	list("Due later", later, func(b engine.LandedBranch) string {
		return "in " + tidyDuration(b.Due.Sub(now).Round(time.Minute).String())
	})
	list("Stay, though "+ref+" has all of them", kept, func(b engine.LandedBranch) string { return b.Kept })
	if len(p.Branches) == 0 {
		fmt.Fprintf(w, "\nNo branch has landed on %s, or all that did are gone.\n", ref)
	}
	return w.Flush()
}

// tidyDuration leaves out the zeros at the end of a duration, such as in 1h0m0s.
func tidyDuration(duration string) string {
	if short, ok := strings.CutSuffix(duration, "m0s"); ok {
		duration = short + "m"
	}
	if short, ok := strings.CutSuffix(duration, "h0m"); ok {
		duration = short + "h"
	}
	return duration
}
