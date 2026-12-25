package engine

import "fmt"

// Follow actual holds, not the branch diagram. A parent may be ready, or a
// request may be waiting on a different ancestor than the displayed parent.
func (q *Queue) nextSteps(target string) {
	byName := map[string]*Request{}
	for i := range q.Requests {
		r := &q.Requests[i]
		byName[r.Branch] = r
	}
	ref := ""
	if target != "main" {
		ref = " -ref " + quote(target)
	}
requests:
	for _, r := range byName {
		if r.State != "held" && r.State != "returned" {
			continue
		}
		if r.Way != nil && r.State == "held" {
			r.Next = fmt.Sprintf("It goes on once %s has landed. If it conflicts then, it is handed back.", r.Way.Branch)
			continue
		}
		seen := map[string]bool{}
		root := r
		for root.BlockedBy != "" && !root.Restack {
			if seen[root.Branch] {
				continue requests
			}
			seen[root.Branch] = true
			parent := byName[root.BlockedBy]
			if parent == nil {
				break
			}
			root = parent
		}

		switch {
		case root.Restack:
			r.Next = fmt.Sprintf("Restack %s with your stacking tool, check the new tip and run trib land%s again.", root.work(), ref)
		case root.BlockedBy != "":
			if q.unlanded.tips[root.BlockedBy] != "" {
				r.Next = "Run trib land" + ref + " on " + q.unlanded.branchOf(root.BlockedBy) + " first."
			}
		case root.State == "returned" && root.Pull != nil && root.Pull.State == "refused":
			r.Next = fmt.Sprintf("Address the requested changes on %s and request another review of %s.", root.Branch, root.Pull)
		case root.State == "returned" && root.Pull.over() && root.Pull.State == "closed":
			r.Next = fmt.Sprintf("Reopen %s, or open another one for %s.", root.Pull, root.Branch)
		case root.State == "returned":
			r.Next = fmt.Sprintf("Run trib explain%s -only %s, fix the branch and resubmit it.", ref, quote(root.work()))
		case root.State == "held" && root.Pull != nil && root.Pull.State == "draft":
			r.Next = fmt.Sprintf("Mark %s on %s ready for review.", root.Pull, root.Branch)
		case root.State == "held" && root.Pull != nil && (root.Pull.State == "review" || root.Pull.State == "changed"):
			r.Next = fmt.Sprintf("Get approval for %s on %s.", root.Pull, root.Branch)
		case root != r && root.State == "held":
			r.Next = root.Branch + " is held. " + root.Why
		case root != r:
			r.Next = fmt.Sprintf("Wait for %s to land. This request stays in the queue.", root.Branch)
		}
	}
}
