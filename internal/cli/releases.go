package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jonnii/trib/internal/engine"
)

func releasesCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var asJSON bool
	var most int
	repo := repositoryFlags(flags)
	flags.BoolVar(&asJSON, "json", false, "")
	flags.IntVar(&most, "n", 10, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("releases needs the name of a stage, such as trib releases production; flags go first")
	}
	if most < 1 {
		return errors.New("-n has to be at least 1")
	}
	t, err := repo.reader()
	if err != nil {
		return err
	}
	report, err := t.SharedReleases(ctx, repo.ref, flags.Arg(0), most)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(os.Stdout, report)
	}
	return writeReleases(os.Stdout, report)
}

func writeReleases(w io.Writer, report *engine.ReleaseReport) error {
	out := bufio.NewWriter(w)
	if len(report.Releases) == 0 {
		fmt.Fprintf(out, "trib hasn't deployed anything to %s\n", report.Stage)
	}
	for i, r := range report.Releases {
		if i > 0 {
			fmt.Fprintln(out)
		}
		notes := []string{}
		if r.Runs {
			notes = append(notes, "runs now")
		}
		if r.Hotfix {
			notes = append(notes, "a hotfix")
		}
		if r.By != "" {
			notes = append(notes, "by "+r.By)
		}
		state := map[engine.PromotionState]string{engine.PromotionStateDeploying: "being deployed", engine.PromotionStateFailed: "failed"}[r.State]
		if state != "" && r.Why != "" {
			state += ": " + r.Why
		}
		if state != "" {
			notes = append(notes, state)
		}
		when := r.Accepted
		if r.Ended != nil {
			when = *r.Ended
		}
		fmt.Fprintf(out, "%s  %s %s\n", when.Local().Format("2006-01-02 15:04"), short(r.Commit), r.Title)
		if len(notes) > 0 {
			fmt.Fprintf(out, "  %s\n", strings.Join(notes, ", "))
		}
		if gave := r.Rollout.Gave(); len(gave) > 0 {
			fmt.Fprintf(out, "  with %s\n", strings.Join(gave, ", "))
		}
		switch {
		case r.Unknown != "":
			fmt.Fprintf(out, "  can't tell what it changed: %s\n", r.Unknown)
		case len(r.Changes)+len(r.Removed) == 0:
			fmt.Fprintln(out, "  the same as before")
		}
		writeReleased(out, "brought", r.Changes)
		writeReleased(out, "took away", r.Removed)
	}
	if report.Older > 0 {
		fmt.Fprintf(out, "\n%d older, see them with -n %d\n", report.Older, len(report.Releases)+report.Older)
	}
	return out.Flush()
}

func writeReleased(out io.Writer, what string, changes []engine.Change) {
	if len(changes) == 0 {
		return
	}
	fmt.Fprintf(out, "  %s %s:\n", what, plural(len(changes), "change"))
	for _, c := range changes {
		note := changeNote(c)
		if note != "" {
			note = "; " + note
		}
		fmt.Fprintf(out, "    %s %s (%s%s)\n", short(c.SHA), c.Title, strings.Join(c.Made, " with "), note)
	}
}

func changeNote(c engine.Change) string {
	if c.Had {
		return "ran there already as a hotfix"
	}
	return c.Gone
}
