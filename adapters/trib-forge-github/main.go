// Command trib-forge-github tells trib which pull requests are open on GitHub, and who
// approved which commit.
//
// It works on the repository that the remote's URL leads to, or on GH_REPO if that is
// set, as [HOST/]OWNER/REPO. For a private repository it needs a token that can read
// pull requests, in TRIB_ADAPTER_GITHUB_TOKEN, GH_TOKEN or GITHUB_TOKEN. It never writes.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

// atOnce is how many requests to GitHub run at the same time.
const atOnce = 8

// approve is what the author of a pull request writes at the start of a review to approve
// it. GitHub doesn't let them press the button, which would leave a person whose agents
// work under their own name without any way to approve.
const approve = "/approve"

// review is the part of a review that matters here. See
// https://docs.github.com/en/rest/pulls/reviews.
type review struct {
	User   *github.User
	State  string // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED or PENDING
	Body   string
	Commit string `json:"commit_id"`
}

func main() { adapter.Forge(pulls) }

func pulls(ctx context.Context, req adapter.PullsRequest) (adapter.PullsAnswer, error) {
	repo, err := github.Open(ctx, req.Remote)
	if err != nil {
		return adapter.PullsAnswer{}, err
	}
	return answer(ctx, repo, req)
}

func answer(ctx context.Context, repo github.Repo, req adapter.PullsRequest) (a adapter.PullsAnswer, err error) {
	open, err := repo.OpenPulls(ctx)
	if err != nil {
		return a, err
	}
	var chosen []github.Pull
	for _, name := range req.Branches {
		if p := choose(github.Of(open, name), req.Target); p != nil {
			chosen = append(chosen, *p)
		}
	}
	said := make([][]adapter.Review, len(chosen))
	if err := each(ctx, len(chosen), func(ctx context.Context, i int) error {
		all, err := github.List[review](ctx, repo, fmt.Sprintf("/pulls/%d/reviews", chosen[i].Number))
		said[i] = lastWords(all, chosen[i].User)
		return err
	}); err != nil {
		return a, err
	}
	// Anyone can approve a pull request in a public repository.
	var people []string
	for _, reviews := range said {
		for _, r := range reviews {
			if !slices.Contains(people, r.By) {
				people = append(people, r.By)
			}
		}
	}
	trusted := make([]bool, len(people))
	if err := each(ctx, len(people), func(ctx context.Context, i int) (err error) {
		trusted[i], err = canPush(ctx, repo, people[i])
		return err
	}); err != nil {
		return a, err
	}
	a.Pulls = []adapter.Pull{}
	for i, p := range chosen {
		a.Pulls = append(a.Pulls, adapter.Pull{Branch: p.Head.Ref, Into: p.Base.Ref, Number: p.Number, Title: p.Title, URL: p.HTMLURL, Draft: p.Draft,
			Reviews: slices.DeleteFunc(said[i], func(r adapter.Review) bool { return !trusted[slices.Index(people, r.By)] })})
	}
	return a, nil
}

// choose picks the pull request that counts for a branch: the one into the target, or
// else the newest.
func choose(pulls []github.Pull, target string) *github.Pull {
	if len(pulls) == 0 {
		return nil
	}
	return &pulls[max(0, slices.IndexFunc(pulls, func(p github.Pull) bool { return p.Base.Ref == target }))]
}

// lastWords returns what each person last decided. The reviews are oldest first.
func lastWords(all []review, author *github.User) (last []adapter.Review) {
	for _, r := range all {
		if r.User == nil || r.User.Type != "User" {
			continue
		}
		says := ""
		switch r.State {
		case "APPROVED":
			says = adapter.Approved
		case "CHANGES_REQUESTED":
			says = adapter.Changes
		case "DISMISSED":
		case "COMMENTED":
			if words := strings.Fields(r.Body); author == nil || author.Login != r.User.Login || len(words) == 0 || words[0] != approve {
				continue
			}
			says = adapter.Approved
		default:
			continue
		}
		last = slices.DeleteFunc(last, func(l adapter.Review) bool { return l.By == r.User.Login })
		if says != "" {
			last = append(last, adapter.Review{By: r.User.Login, Says: says, Commit: r.Commit})
		}
	}
	return last
}

func canPush(ctx context.Context, repo github.Repo, login string) (bool, error) {
	var has struct{ Permission string }
	err := repo.Get(ctx, "/collaborators/"+url.PathEscape(login)+"/permission", &has)
	if errors.Is(err, github.ErrNotFound) {
		return false, nil
	}
	return has.Permission == "admin" || has.Permission == "write", err
}

// each calls something for every number below n, a few at a time, and returns the first
// error.
func each(ctx context.Context, n int, do func(context.Context, int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	slots := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			if err := do(ctx, i); err != nil {
				stop(err)
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}
