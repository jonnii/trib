// Command trib-forge-github tells trib which pull requests are open on GitHub, and who
// approved which commit.
//
// It works on the repository that the remote's URL leads to, or on GH_REPO if that is
// set, as [HOST/]OWNER/REPO. For a private repository it needs a token that can read
// pull requests, in TRIB_ADAPTER_GITHUB_TOKEN, GH_TOKEN or GITHUB_TOKEN. It never writes.
//
// It also reads GitHub's webhooks, which have to be signed with the secret in
// TRIB_ADAPTER_GITHUB_WEBHOOK_SECRET.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

// atOnce is how many requests to GitHub run at the same time.
const atOnce = 8

// review is the part of a review that matters here. See
// https://docs.github.com/en/rest/pulls/reviews.
type review struct {
	User   *github.User
	State  string // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED or PENDING
	Body   string
	Commit string    `json:"commit_id"`
	Time   time.Time `json:"submitted_at"`
}

// comment is the same for an ordinary comment, which isn't about any commit. See
// https://docs.github.com/en/rest/issues/comments.
type comment struct {
	User *github.User
	Body string
	// Editing a comment doesn't change this, so it can't move an approval to newer work.
	Time time.Time `json:"created_at"`
}

// approves says whether a text approves a pull request. GitHub doesn't let its author press
// the button, which would leave a person whose agents work under their own name without
// any way to approve. Without the slash there can't be anything else in the text, because
// "approved once the tests pass" isn't an approval.
func approves(text string) bool {
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 {
		return false
	}
	word := strings.TrimRight(words[0], ".!")
	return word == "/approve" || word == "/approved" || len(words) == 1 && (word == "approve" || word == "approved")
}

func main() { adapter.ForgeWithNews(pulls, news) }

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
	var rest []string
	for _, name := range req.Branches {
		if p := choose(github.Of(open, name), req.Target); p != nil {
			chosen = append(chosen, *p)
		} else {
			rest = append(rest, name)
		}
	}
	if len(rest) > 0 {
		closed, err := repo.ClosedPulls(ctx)
		if err != nil {
			return a, err
		}
		for _, name := range rest {
			if of := github.Of(closed, name); len(of) > 0 {
				p := slices.MaxFunc(of, func(a, b github.Pull) int { return a.Number - b.Number })
				a.Closed = append(a.Closed, adapter.Pull{Head: p.Head.SHA, Branch: p.Head.Ref, Into: p.Base.Ref, Number: p.Number, Title: p.Title, URL: p.HTMLURL, Ended: p.Closed, Merged: !p.Merged.IsZero()})
			}
		}
	}
	said := make([][]adapter.Review, len(chosen))
	if err := each(ctx, len(chosen), func(ctx context.Context, i int) error {
		reviews, err := github.List[review](ctx, repo, fmt.Sprintf("/pulls/%d/reviews", chosen[i].Number))
		if err != nil {
			return err
		}
		comments, err := github.List[comment](ctx, repo, fmt.Sprintf("/issues/%d/comments", chosen[i].Number))
		for _, c := range comments {
			reviews = append(reviews, review{User: c.User, State: "COMMENTED", Body: c.Body, Time: c.Time})
		}
		slices.SortStableFunc(reviews, func(a, b review) int { return a.Time.Compare(b.Time) })
		said[i] = lastWords(reviews)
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
		a.Pulls = append(a.Pulls, adapter.Pull{Head: p.Head.SHA, Branch: p.Head.Ref, Into: p.Base.Ref, Number: p.Number, Title: p.Title, URL: p.HTMLURL, Draft: p.Draft, Stacked: p.Stack != nil,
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
func lastWords(all []review) (last []adapter.Review) {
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
			if !approves(r.Body) {
				continue
			}
			says = adapter.Approved
		default:
			continue
		}
		last = slices.DeleteFunc(last, func(l adapter.Review) bool { return l.By == r.User.Login })
		if says != "" {
			word := adapter.Review{By: r.User.Login, Says: says, Commit: r.Commit}
			if r.Commit == "" {
				word.Time = r.Time
			}
			last = append(last, word)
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
