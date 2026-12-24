package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/jonnii/trib/internal/engine"
)

func hotfix(ctx context.Context, w io.Writer, t *engine.Trib, main, name, branch string) error {
	out := bufio.NewWriter(w)
	if branch != "" {
		base, pending, err := t.StartHotfix(ctx, main, name, branch)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "made %s off %s, which is what %s runs", branch, short(base), name)
		if pending {
			fmt.Fprint(out, " with the hotfixes that wait to go there")
		}
		fmt.Fprintf(out, "\nmend it there, then run\n  trib commit -m \"what it does\"\n  trib land -hotfix %s\n"+
			"if there is no time for a check, skip it for now with trib commit -skip name -why \"the reason\"\n", name)
	} else {
		base, line, err := t.HotfixStatus(ctx, main, name)
		if err != nil {
			return err
		}
		writeHotfixStatus(out, name, base, line)
	}
	return out.Flush()
}

func writeHotfixStatus(out io.Writer, name, base string, line *engine.HotfixLine) {
	if line == nil {
		fmt.Fprintf(out, "%s runs %s, which has no hotfixes\nto start one:\n  trib hotfix %s fix/something\n", name, short(base), name)
		return
	}
	fmt.Fprintf(out, "hotfixes for %s, on top of %s\n", name, short(line.Base))
	writeHotfixes(out, name, line)
}

func writeHotfixes(out io.Writer, stage string, h *engine.HotfixLine) {
	for _, r := range h.Requests {
		state := r.State
		if state == engine.QueueStateWaiting {
			state = "queued"
		}
		fmt.Fprintf(out, "  hotfix %-8s %s (%s)\n", state, r.Title, r.Branch)
		if r.Why != "" {
			fmt.Fprintf(out, "           %s\n", r.Why)
		}
	}
	for _, f := range h.Fixes {
		where := "waits to go to " + stage
		if f.Live {
			where = "is on " + stage
		}
		has := "the main branch doesn't have it yet"
		if f.In != "" {
			has = fmt.Sprintf("%s in %s", f.How, short(f.In))
		} else if h.Merge != nil && h.Merge.Why != "" {
			has = h.Merge.Why
		}
		fmt.Fprintf(out, "  hotfix %s %s\n           it %s; %s\n", short(f.SHA), f.Title, where, has)
		if len(f.Skipped) > 0 {
			fmt.Fprintf(out, "           skipped %s: %s%s\n", strings.Join(f.Skipped, ", "), f.Why, f.SkippedResults())
		}
	}
}
