package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/jonnii/trib/internal/engine"
)

func promoteCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var ref, from string
	var asJSON, local bool
	wait := waitFlags(flags)
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&from, "from", "", "")
	flags.BoolVar(&asJSON, "json", false, "")
	flags.BoolVar(&local, "local", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() < 1 || flags.NArg() > 2 {
		return errors.New("promote needs the name of a stage, and then maybe a commit, such as trib promote production; flags go first")
	}
	if err := validateWait(wait); err != nil {
		return err
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: local})
	if err != nil {
		return err
	}
	opts := engine.PromoteOptions{
		Branch: ref, Stage: flags.Arg(0), Commit: flags.Arg(1), From: from, Wait: *wait,
	}
	// Without -from this only shows what would change. With -from the
	// watcher checks that the environment still runs the expected commit.
	if from != "" {
		return t.Promote(ctx, opts)
	}
	preview, err := t.PreviewPromotion(ctx, opts)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(os.Stdout, preview.Manifest)
	}
	last, err := t.LastPromotion(preview.Stage)
	if err != nil {
		return err
	}
	return writePromotionPreview(os.Stdout, preview, last)
}

func writePromotionPreview(w io.Writer, preview *engine.PromotionPreview, last *engine.Promotion) error {
	out := bufio.NewWriter(w)
	m := preview.Manifest
	writeManifest(out, m)
	if last != nil {
		fmt.Fprintf(out, "\nlast time: %s\n", last)
	}
	switch {
	case m.Refused != "" || m.From == m.To.SHA:
	case preview.DeployError != nil:
		fmt.Fprintf(out, "\ndeploy %s your usual way, and trib checks it there\n", short(m.To.SHA))
	case preview.Shared:
		seen := "unknown"
		if m.From != "" {
			seen = short(m.From)
		}
		fmt.Fprintf(out, "\nto do it:\n  trib promote -from %s %s %s\nto see every line:\n  git diff %s %s\n", seen, m.Stage, short(m.To.SHA), seen, short(m.To.SHA))
	}
	return out.Flush()
}

func proofText(p engine.Proof) string {
	switch p.By {
	case engine.ProofCommit:
		return "passed before committing"
	case engine.ProofLand:
		return "passed before landing"
	case engine.ProofRun:
		return "passed"
	case engine.ProofLater:
		return "passed later, on " + short(p.Commit)
	case engine.ProofSkipped:
		return "skipped"
	case engine.ProofNone: // No check result is on record.
	}
	return "not proven"
}

// Keep the first occurrence of each explanation in manifest order.
func brief(proofs []engine.Proof) string {
	names := map[string][]string{}
	var words []string
	for _, p := range proofs {
		word := proofText(p)
		if names[word] == nil {
			words = append(words, word)
		}
		names[word] = append(names[word], p.Name)
	}
	for i, word := range words {
		words[i] = strings.Join(names[word], ", ") + " " + word
	}
	return strings.Join(words, "; ")
}

func writeManifest(out io.Writer, m *engine.Manifest) {
	switch {
	case m.From == "":
		fmt.Fprintf(out, "%s would run %s %s\n", m.Stage, short(m.To.SHA), m.To.Title)
	case m.From == m.To.SHA:
		fmt.Fprintf(out, "%s already runs %s %s\n", m.Stage, short(m.To.SHA), m.To.Title)
	case m.Back:
		fmt.Fprintf(out, "%s would go back from %s to %s %s\n", m.Stage, short(m.From), short(m.To.SHA), m.To.Title)
	default:
		fmt.Fprintf(out, "%s would go from %s to %s %s\n", m.Stage, short(m.From), short(m.To.SHA), m.To.Title)
	}
	if m.Refused != "" {
		fmt.Fprintf(out, "  it can't be promoted: %s\n", m.Refused)
	}
	if len(m.Changes) > 0 {
		fmt.Fprintf(out, "  %s, %s, +%d -%d\n", plural(len(m.Changes), "change"), plural(m.Files, "file"), m.Added, m.Cut)
	}
	fmt.Fprintf(out, "  %s on %s: %s\n", short(m.To.SHA), m.After, m.Verification)
	if len(m.Proof) > 0 {
		fmt.Fprintf(out, "  %s\n", brief(m.Proof))
	}
	if len(m.Look) > 0 {
		fmt.Fprint(out, "\nworth a look:\n")
		for _, l := range m.Look {
			fmt.Fprintf(out, "  %s\n", l)
		}
	}
	if len(m.Changes) > 0 {
		if m.Back {
			fmt.Fprint(out, "\nit would take away:\n")
		} else {
			fmt.Fprint(out, "\nit would bring:\n")
		}
	}
	for _, c := range m.Changes {
		how := changeNote(c)
		if how == "" {
			how = brief(c.Proof)
		}
		if how != "" {
			how = "\n           " + how
		}
		fmt.Fprintf(out, "  %s %s\n           %s, %s, +%d -%d%s\n", short(c.SHA), c.Title, strings.Join(c.Made, " with "), plural(len(c.Files), "file"), c.Added, c.Cut, how)
	}
}
