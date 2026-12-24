package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A comparison is between two fixed tips, independent of queue order.
type comparison struct {
	Branch    string   `json:"branch"`
	SHA       string   `json:"sha"`
	State     string   `json:"state"`
	Conflicts []string `json:"conflicts,omitempty"`
	Shared    []string `json:"shared,omitempty"`
	Unrelated bool     `json:"unrelated,omitempty"`
}

type preview struct {
	Restack string       `json:"restack,omitempty"` // parent missing from HEAD
	Head    string       `json:"head"`
	Against []comparison `json:"against"`
}

// Conflicts previews committed work without changing the index or asking to land.
func (t *Trib) Conflicts(ctx context.Context, branch string, asJSON bool) error {
	s, err := t.Snapshot(ctx, branch)
	if err != nil {
		return err
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	current, err := t.repo.commands().CurrentBranch(ctx)
	if err != nil && exitCode(err) != 1 {
		return err
	}
	p := preview{Head: head, Against: []comparison{{Branch: s.Branch, SHA: s.Commits[0].SHA, State: "target"}}}
	parent := ""
	if s.Queue != nil {
		for _, q := range s.Queue.Requests {
			if q.Branch == current {
				parent = q.On
				if q.Restack && head == q.SHA {
					p.Restack = q.BlockedBy
				}
			} else {
				p.Against = append(p.Against, comparison{Branch: q.Branch, SHA: q.SHA, State: q.State})
			}
		}
		for _, b := range s.Queue.Branches {
			if b.Name == current {
				parent = b.On
			} else if b.State != "dormant" && !b.Pull.over() {
				p.Against = append(p.Against, comparison{Branch: b.Name, SHA: b.SHA, State: b.State})
			}
		}
	}
	if parent != "" {
		u := s.Queue.unlanded
		if sha := u.finished(parent); sha != "" {
			_, err := t.repo.commands().Run(ctx, "merge-base", "--is-ancestor", sha, head)
			if exitCode(err) == 1 {
				p.Restack = parent
			} else if err != nil {
				return err
			}
		}
	}
	target := p.Against[0].SHA
	var own map[string]bool
	for i := range p.Against {
		c := &p.Against[i]
		if err := c.compare(ctx, t.repo, head); err != nil {
			return fmt.Errorf("comparing with %s: %w", c.Branch, err)
		}
		if i == 0 || p.Against[0].Unrelated || len(c.Conflicts)+len(c.Shared) == 0 {
			continue
		}
		// Other branches can predate changes already on the target. Don't
		// attribute those changes to HEAD. A rename can put a conflict on
		// a path we didn't edit, so confirm it also conflicts without us.
		if own == nil {
			paths, err := t.repo.commands().Run(ctx, "diff", "--name-only", "--no-renames", "-z", target+"..."+head)
			if err != nil {
				return err
			}
			own = map[string]bool{}
			for file := range strings.SplitSeq(paths, "\x00") {
				own[file] = true
			}
		}
		inherited := func(file string) bool { return !own[file] }
		c.Shared = slices.DeleteFunc(c.Shared, inherited)
		if slices.ContainsFunc(c.Conflicts, inherited) {
			baseline := comparison{SHA: c.SHA}
			if err := baseline.compare(ctx, t.repo, target); err != nil {
				return err
			}
			c.Conflicts = slices.DeleteFunc(c.Conflicts, func(file string) bool { return inherited(file) && slices.Contains(baseline.Conflicts, file) })
		}
	}
	if asJSON {
		return json.NewEncoder(t.out).Encode(p)
	}
	fmt.Fprintf(t.out, "Compared committed HEAD %s with %d tips, including %s.\n", short(head), len(p.Against), s.Branch)
	if p.Restack != "" {
		fmt.Fprintf(t.out, "Parent %s changed. Restack with your stacking tool and check again before submitting.\n", p.Restack)
	}
	found := false
	for _, c := range p.Against {
		if c.Unrelated {
			fmt.Fprintf(t.out, "%s shares no history with HEAD. Skipped.\n", c.Branch)
			continue
		}
		for _, file := range c.Conflicts {
			found = true
			fmt.Fprintf(t.out, "conflict with %s (%s) in %s\n", c.Branch, c.State, strconv.Quote(file))
		}
		for _, file := range c.Shared {
			fmt.Fprintf(t.out, "shared with %s (%s), merges cleanly in %s\n", c.Branch, c.State, strconv.Quote(file))
		}
	}
	if !found {
		fmt.Fprintln(t.out, "No conflicts in the comparisons Git could make.")
	} else if len(p.Against[0].Conflicts) > 0 {
		fmt.Fprintln(t.out, "Resolve conflicts with the target before landing. If a parent changed, restack with your stacking tool and check again.")
	} else {
		fmt.Fprintln(t.out, "Coordinate with the other branches before landing. Check again when the target changes.")
	}
	return nil
}

func (c *comparison) compare(ctx context.Context, r Repo, head string) error {
	base, err := r.commands().Run(ctx, "merge-base", c.SHA, head)
	if exitCode(err) == 1 {
		c.Unrelated = true
		return nil
	}
	if err != nil {
		return err
	}
	if base == head || base == c.SHA {
		return nil
	}
	// Ask Git even when the two sets of paths are disjoint. Directory renames
	// and file/directory conflicts can involve different names on each side.
	out, err := r.commands().Run(ctx, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", c.SHA, head)
	blocked := map[string]bool{}
	if exitCode(err) == 1 {
		_, names, _ := strings.Cut(out, "\x00")
		for name := range strings.SplitSeq(names, "\x00") {
			if name != "" {
				blocked[name] = true
				c.Conflicts = append(c.Conflicts, name)
			}
		}
		if len(c.Conflicts) == 0 {
			return err
		}
	} else if err != nil {
		return err
	}
	changed := map[string]bool{}
	for i, tip := range []string{head, c.SHA} {
		files, err := r.commands().Run(ctx, "diff", "--no-renames", "--name-only", "-z", base, tip)
		if err != nil {
			return err
		}
		for file := range strings.SplitSeq(files, "\x00") {
			if file == "" {
				continue
			}
			if i == 0 {
				changed[file] = true
			} else if changed[file] && !blocked[file] {
				c.Shared = append(c.Shared, file)
			}
		}
	}
	return nil
}
