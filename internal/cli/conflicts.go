package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/jonnii/trib/internal/engine"
)

func writeConflicts(out io.Writer, p *engine.ConflictPreview, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(p)
	}
	w := bufio.NewWriter(out)
	fmt.Fprintf(w, "Compared committed HEAD %s with %d tips, including %s.\n", p.Head[:min(len(p.Head), 8)], len(p.Against), p.Against[0].Branch)
	if p.Restack != "" {
		fmt.Fprintf(w, "Parent %s changed. Restack with your stacking tool and check again before submitting.\n", p.Restack)
	}
	found := false
	for _, c := range p.Against {
		if c.Unrelated {
			fmt.Fprintf(w, "%s shares no history with HEAD. Skipped.\n", c.Branch)
			continue
		}
		for _, file := range c.Conflicts {
			found = true
			fmt.Fprintf(w, "conflict with %s (%s) in %s\n", c.Branch, c.State, strconv.Quote(file))
		}
		for _, file := range c.Shared {
			fmt.Fprintf(w, "shared with %s (%s), merges cleanly in %s\n", c.Branch, c.State, strconv.Quote(file))
		}
	}
	if !found {
		fmt.Fprintln(w, "No conflicts in the comparisons Git could make.")
	} else if len(p.Against[0].Conflicts) > 0 {
		fmt.Fprintln(w, "Resolve conflicts with the target before landing. If a parent changed, restack with your stacking tool and check again.")
	} else {
		fmt.Fprintln(w, "Coordinate with the other branches before landing. Check again when the target changes.")
	}
	return w.Flush()
}
