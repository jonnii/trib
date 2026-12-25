package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// A ConflictComparison is between two fixed tips, independent of queue order.
type ConflictComparison struct {
	Branch    string   `json:"branch"`
	SHA       string   `json:"sha"`
	State     string   `json:"state"`
	Conflicts []string `json:"conflicts,omitempty"`
	Shared    []string `json:"shared,omitempty"`
	Unrelated bool     `json:"unrelated,omitempty"`
}

// ConflictPreview lists the target first, followed by other active tips.
type ConflictPreview struct {
	Restack string               `json:"restack,omitempty"` // parent missing from HEAD
	Head    string               `json:"head"`
	Against []ConflictComparison `json:"against"`
}

// Conflicts previews committed work without changing the index or asking to land.
func (t *Trib) Conflicts(ctx context.Context, branch string) (*ConflictPreview, error) {
	s, err := t.Snapshot(ctx, branch)
	if err != nil {
		return nil, err
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return nil, err
	}
	current, err := t.repo.commands().CurrentBranch(ctx)
	if err != nil && exitCode(err) != 1 {
		return nil, err
	}
	p := ConflictPreview{Head: head, Against: []ConflictComparison{{Branch: s.Branch, SHA: s.Commits[0].SHA, State: "target"}}}
	parent := ""
	if s.Queue != nil {
		for _, q := range s.Queue.Requests {
			if q.Branch == current {
				parent = q.On
				if q.Restack && head == q.SHA {
					p.Restack = q.BlockedBy
				}
			} else {
				p.Against = append(p.Against, ConflictComparison{Branch: q.Branch, SHA: q.SHA, State: string(q.State)})
			}
		}
		for _, b := range s.Queue.Branches {
			if b.Name == current {
				parent = b.On
			} else if b.State != "dormant" && !b.Pull.over() {
				p.Against = append(p.Against, ConflictComparison{Branch: b.Name, SHA: b.SHA, State: b.State})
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
				return nil, err
			}
		}
	}
	if err := t.repo.compareAll(ctx, head, p.Against, true); err != nil {
		return nil, err
	}
	return &p, nil
}

// compareAll compares head with other tips, the target first. Only shared looks for files
// that both sides changed cleanly.
func (r Repo) compareAll(ctx context.Context, head string, against []ConflictComparison, shared bool) error {
	target := against[0].SHA
	// Warnings only need conflicts. The full preview also needs each
	// merge base to find files changed cleanly on both sides.
	batched := !shared && len(against) > 1 && r.batchConflicts(ctx, head, against)
	var own map[string]bool
	for i := range against {
		c := &against[i]
		if !batched {
			if err := c.compare(ctx, r, head, shared); err != nil {
				return fmt.Errorf("comparing with %s: %w", c.Branch, err)
			}
		}
		if i == 0 || against[0].Unrelated || len(c.Conflicts)+len(c.Shared) == 0 {
			continue
		}
		// Other branches can predate changes already on the target. Don't
		// attribute those changes to HEAD. A rename can put a conflict on
		// a path we didn't edit, so confirm it also conflicts without us.
		if own == nil {
			paths, err := r.commands().Run(ctx, "diff", "--name-only", "--no-renames", "-z", target+"..."+head)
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
			baseline := ConflictComparison{SHA: c.SHA}
			if err := baseline.compare(ctx, r, target, false); err != nil {
				return err
			}
			c.Conflicts = slices.DeleteFunc(c.Conflicts, func(file string) bool { return inherited(file) && slices.Contains(baseline.Conflicts, file) })
		}
	}
	return nil
}

func (c *ConflictComparison) compare(ctx context.Context, r Repo, head string, shared bool) error {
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
	if !shared {
		return nil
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

// batchConflicts asks Git for all independent merges in one process. Fall
// back to individual comparisons for unrelated histories or older Git.
func (r Repo) batchConflicts(ctx context.Context, head string, against []ConflictComparison) bool {
	if !isID(head) {
		return false
	}
	var input strings.Builder
	for _, c := range against {
		if !isID(c.SHA) {
			return false
		}
		input.WriteString(c.SHA + " " + head + "\n")
	}
	out, err := r.commands().Input(ctx, input.String(), "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", "--stdin")
	if err != nil {
		return false
	}

	// Each NUL-delimited record ends with an empty field. Validate the
	// entire batch before assigning any paths to their branches.
	files := make([][]string, len(against))
	for i := range against {
		record, rest, ok := strings.Cut(out, "\x00\x00")
		if !ok {
			return false
		}
		out = rest
		status, result, _ := strings.Cut(record, "\x00")
		tree, names, _ := strings.Cut(result, "\x00")
		if !isID(tree) {
			return false
		}
		switch {
		case status == "1" && names == "":
		case status == "0" && names != "":
			files[i] = strings.Split(names, "\x00")
		default:
			return false
		}
	}
	if out != "" {
		return false
	}
	for i := range against {
		against[i].Conflicts = files[i]
	}
	return true
}
