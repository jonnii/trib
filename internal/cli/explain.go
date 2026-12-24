package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jonnii/trib/internal/engine"
)

func short(sha string) string { return sha[:min(len(sha), 8)] }

func writeExplanation(w io.Writer, e *engine.Explanation, only string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(e)
	}
	out := bufio.NewWriter(w)
	if len(e.Breaks) == 0 && only != "" {
		fmt.Fprintf(out, "nothing about %s is broken\n", only)
	} else if len(e.Breaks) == 0 {
		fmt.Fprintf(out, "nothing is broken on %s at %s\n", e.Branch, short(e.Commit))
	}
	for i, b := range e.Breaks {
		if i > 0 {
			fmt.Fprintln(out)
		}
		writeBreak(out, b)
	}
	return out.Flush()
}

func writeBreak(out io.Writer, b engine.Break) {
	what := map[string]string{"broken": "BROKEN", "stuck": "STUCK", "stopped": "STOPPED", "taken-out": "TAKEN OUT", "handed-back": "HANDED BACK", "leftovers": "LEFTOVERS"}[b.Kind]
	fmt.Fprintf(out, "%s: ", what)
	if b.Commit != "" && b.Title != "" {
		fmt.Fprintf(out, "%s %s", short(b.Commit), b.Title)
		if b.Author != "" {
			fmt.Fprintf(out, " (%s)", b.Author)
		}
		if b.Branch != "" {
			fmt.Fprintf(out, ", from %s", b.Branch)
		}
		fmt.Fprint(out, "\n  ")
	}
	fmt.Fprintln(out, b.Why)
	if b.Since != nil {
		fmt.Fprintf(out, "  since %s\n", b.Since.Local().Format("2006-01-02 15:04:05"))
	}
	for _, f := range b.Found {
		fmt.Fprintf(out, "  %s\n", f)
	}
	for _, c := range b.Checks {
		if len(c.Files) > 0 {
			fmt.Fprintf(out, "  %s sees only %s\n", c.Name, strings.Join(c.Files, " "))
		}
		if c.Env != nil {
			fmt.Fprintf(out, "  %s gets no variables but the usual ones and %q\n", c.Name, c.Env)
		}
	}
	section := func(title string, lines ...string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(out, "\n  %s:\n", title)
		for _, l := range lines {
			for line := range strings.Lines(l) {
				fmt.Fprintf(out, "    %s\n", strings.TrimRight(line, "\n"))
			}
		}
	}
	var suspects []string
	for _, c := range b.Suspects {
		suspects = append(suspects, fmt.Sprintf("%s %s (%s)", short(c.SHA), c.Title, c.Author))
	}
	section("it could be", suspects...)
	if o := strings.TrimSpace(b.Output); o != "" {
		section("output", o)
	}
	section("to reproduce it", b.Reproduce...)
	if b.Next != "" {
		fmt.Fprintf(out, "\n  %s\n", b.Next)
	}
}
