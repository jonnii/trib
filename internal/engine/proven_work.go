package engine

import (
	"slices"
	"strings"
)

// Whether work that landed came with evidence, for PastLanding.
const (
	cameProven   = "some"
	cameUnproven = "none"
)

// markProven says which of the landings came with evidence, oldest first as they are given.
// Files that no check needs don't matter: work with only those has no answer, and a commit
// with only those after a checked one takes nothing away from that. It goes by what the work
// says, so evidence that an amended commit still has of other files counts too.
func (r Repo) markProven(head string, landings []PastLanding, needed []string) error {
	if len(landings) == 0 {
		return nil
	}
	span := landings[0].Commit + "^.." + head
	out, err := r.git("log", pastFormat, span)
	if err != nil {
		return err
	}
	commits := map[string]*pastCommit{}
	for _, c := range parsedHistory.parse(out) {
		commits[c.sha] = c
	}
	// Without the full history git leaves out what it thinks a merge made irrelevant.
	specs := append([]string{":(top)"}, pathspecs(needed)...)
	out, err = r.git(append([]string{"log", "--full-history", "--no-merges", "--format=%H", span, "--"}, specs...)...)
	if err != nil {
		return err
	}
	matters := map[string]bool{}
	for sha := range strings.FieldsSeq(out) {
		matters[sha] = true
	}

	var main []*pastCommit // newest first
	for c := commits[head]; c != nil; {
		main = append(main, c)
		if len(c.parents) == 0 {
			break
		}
		c = commits[c.parents[0]]
	}
	at := map[string]*PastLanding{}
	for i := range landings {
		at[landings[i].Commit] = &landings[i]
	}
	landed := map[string]bool{}
	for _, c := range slices.Backward(main) {
		landed[c.sha] = true
		if len(c.parents) != 2 {
			continue
		}
		changed := false
		for next := []string{c.parents[1]}; len(next) > 0; {
			sha := next[len(next)-1]
			next = next[:len(next)-1]
			if w := commits[sha]; w != nil && !landed[sha] {
				landed[sha] = true
				changed = changed || matters[sha]
				next = append(next, w.parents...)
			}
		}
		if l := at[c.sha]; l != nil && changed {
			l.Evidence = cameUnproven
			if provenTip(commits, c.parents[1], matters) {
				l.Evidence = cameProven
			}
		}
	}
	return nil
}

// provenTip looks for evidence on the last commit of some work, and before it for as long as
// the files that checks need stay the same. A merge brings in files that were never checked
// together, so it needs evidence of its own.
func provenTip(commits map[string]*pastCommit, sha string, matters map[string]bool) bool {
	for c := commits[sha]; c != nil; c = commits[c.parents[0]] {
		if len(c.proofs) > 0 {
			return true
		}
		if matters[c.sha] || len(c.parents) != 1 {
			return false
		}
	}
	return false
}
