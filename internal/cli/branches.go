package cli

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

const sayAtMost = 20

// A submitted stack already lists its members. Match the PR and the exact
// tip so subsequent work on a member branch remains visible.
func writeBranches(out io.Writer, branches []engine.Branch, requests []engine.Request) {
	type member struct {
		branch, sha string
		pr          int
	}
	submitted := make(map[member]bool)
	for _, r := range requests {
		if r.Stack == nil {
			continue
		}
		for _, m := range r.Stack.Members {
			submitted[member{m.Branch, m.SHA, m.PR}] = true
		}
	}
	var active, over []engine.Branch
	for _, b := range branches {
		if b.Pull != nil && submitted[member{b.Name, b.SHA, b.Pull.Number}] {
			continue
		}
		if b.Pull != nil && b.Pull.Ended != nil {
			over = append(over, b)
		} else {
			active = append(active, b)
		}
	}
	branches = active
	defer sayClosed(out, over)
	if len(branches) == 0 {
		return
	}
	fmt.Fprint(out, "\nbeing worked on:\n")
	var dormant []string
	said := 0
	for _, b := range branches {
		if b.State == "dormant" {
			dormant = append(dormant, b.Name)
			continue
		}
		if said++; said > sayAtMost {
			continue
		}
		fmt.Fprintf(out, "  %s (%s)\n           %s\n", b.Title, b.Name, branchProgress(b))
		writeExtent(out, b.Extent, b.On, b.OnSource)
		if p := b.Pull; p != nil {
			fmt.Fprintf(out, "           %s\n", cmp.Or(p.ApprovalReason(), fmt.Sprintf("%s is approved: %s", p, p.URL)))
		}
	}
	if said > sayAtMost {
		fmt.Fprintf(out, "  and %d more\n", said-sayAtMost)
	}
	if len(dormant) > 0 {
		fmt.Fprintf(out, "  nothing for over a day on %s\n", strings.Join(dormant, ", "))
	}
}

// sayClosed prints the branches that are only left over from a closed pull request.
func sayClosed(out io.Writer, branches []engine.Branch) {
	if len(branches) == 0 {
		return
	}
	fmt.Fprint(out, "\npull request closed, branch still there:\n")
	for _, b := range branches[:min(len(branches), sayAtMost)] {
		fmt.Fprintf(out, "  %s (%s)\n           %s was %s %s ago: %s\n", b.Pull.Title, b.Name, b.Pull, b.Pull.State, ago(*b.Pull.Ended), b.Pull.URL)
	}
	if len(branches) > sayAtMost {
		fmt.Fprintf(out, "  and %d more\n", len(branches)-sayAtMost)
	}
}

// progress says how far work has got.
func branchProgress(b engine.Branch) string {
	done := commits(b.Commits)
	if b.Commits == 0 {
		done = "no commits yet"
	}
	if b.Started != nil {
		done = "started " + ago(*b.Started) + " ago, " + done
	}
	if b.Hotfix != "" {
		done = "hotfix for " + b.Hotfix + ", " + done
	}
	if b.State == "quiet" {
		return done + ", no activity for " + ago(b.Time)
	}
	if b.Started != nil && b.Commits == 0 {
		return done
	}
	return done + ", last active " + ago(b.Time) + " ago"
}

// ago is how long something has been, as people say it.
func ago(when time.Time) string {
	switch d := time.Since(when); {
	case d < time.Minute:
		return "under 1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func writeExtent(out io.Writer, e engine.Extent, on, source string) {
	if on != "" {
		fmt.Fprintf(out, "           built on %s (%s)\n", on, source)
	}
	var proofs []string
	for _, check := range e.Passed {
		proofs = append(proofs, check+" @ "+short(e.Evidence[check]))
	}
	if len(proofs) > 0 {
		fmt.Fprintln(out, "           evidence for this tip:", strings.Join(proofs, ", "))
	}
	if len(e.Unproven) > 0 {
		fmt.Fprintln(out, "           no matching evidence:", strings.Join(e.Unproven, ", "))
	}
}
