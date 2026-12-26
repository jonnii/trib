package engine

import (
	"context"
	"slices"

	"github.com/jonnii/trib/internal/config"
)

// Unproven names the checks of the first stage that have to run before the newest commit can
// land, because of what it changed. It only looks at this clone. A check that says why it was
// left out isn't named, and neither is one that sees the same files as in the commit below,
// since that was said about the one below. It names nothing in the middle of a rebase, or if
// the project has no trib.yaml.
func (t *Trib) Unproven(ctx context.Context, branch string) ([]string, error) {
	if _, err := t.repo.commands().CurrentBranch(ctx); err != nil {
		return nil, nil // such as in a rebase
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return nil, err
	}
	if has, err := t.repo.git("ls-tree", "--name-only", head, "--", config.File); err != nil || has == "" {
		return nil, err
	}
	asked, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	stage := asked.Stages[0]
	if stage.Environment != "" {
		return nil, nil
	}
	past, err := t.repo.past(head)
	if err != nil {
		return nil, err
	}
	skipped := words(said(past[0].message, skipTrailer))
	stage.Checks = slices.DeleteFunc(slices.Clone(stage.Checks), func(c string) bool { return slices.Contains(skipped, c) })
	// The last report that was fetched says which passes don't count.
	t.live = &reporter{wake: make(chan struct{}, 1)}
	t.live.open(t.repo, stage.Name, false)
	found, _, err := t.evidenceBeyond(head, branch)
	if err != nil {
		return nil, err
	}
	checks, err := t.planChecks(asked, stage, head, found)
	if err != nil {
		return nil, err
	}
	checks = slices.DeleteFunc(checks, func(c plannedCheck) bool { return c.evidence != "" })
	if len(checks) == 0 {
		return nil, nil
	}
	before := map[EvidenceKey]bool{}
	if parents := past[0].parents; len(parents) > 0 {
		// It can lack trib.yaml, or have one that no version here reads.
		if below, err := t.repo.config(parents[0]); err == nil && below.Stages[0].Environment == "" {
			old, err := t.planChecks(below, below.Stages[0], parents[0], nil)
			if err != nil {
				return nil, err
			}
			for _, c := range old {
				before[c.key] = true
			}
		}
	}
	var names []string
	for _, c := range checks {
		if !before[c.key] {
			names = append(names, c.name)
		}
	}
	return names, nil
}
