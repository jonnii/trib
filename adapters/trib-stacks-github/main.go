// Command trib-stacks-github tells trib which branches build on which, from the open
// pull requests on GitHub. In a stack made with GitHub's own stacked pull requests, each
// one's base is the branch below it, and so it is when someone chains them by hand.
//
// It works on the repository that the remote's URL leads to, or on GH_REPO if that is
// set, as [HOST/]OWNER/REPO. For a private repository it needs a token that can read
// pull requests, in TRIB_ADAPTER_GITHUB_TOKEN, GH_TOKEN or GITHUB_TOKEN.
package main

import (
	"context"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

func main() { adapter.StacksThatLand(stacks, prepare, finish) }

func stacks(ctx context.Context, req adapter.StacksRequest) (a adapter.StacksAnswer, err error) {
	repo, err := github.Open(ctx, req.Remote)
	if err != nil {
		return a, err
	}
	pulls, err := repo.OpenPulls(ctx)
	if err != nil {
		return a, err
	}
	return adapter.StacksAnswer{Branches: stacked(pulls, req.Branches)}, nil
}

// stacked returns the base of each branch's pull request. If a branch has several, the
// one in a stack counts, or else the newest.
func stacked(pulls []github.Pull, branches []string) (found []adapter.StackedBranch) {
	for _, name := range branches {
		var on *github.Pull
		for _, p := range github.Of(pulls, name) {
			if on == nil || on.Stack == nil && p.Stack != nil {
				on = &p
			}
		}
		if on != nil {
			found = append(found, adapter.StackedBranch{Name: name, On: on.Base.Ref})
		}
	}
	return found
}
