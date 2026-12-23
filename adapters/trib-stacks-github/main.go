// Command trib-stacks-github tells trib which branches build on which, from the open
// pull requests on GitHub. In a stack made with GitHub's own stacked pull requests, each
// one's base is the branch below it, and so it is when someone chains them by hand.
//
// It works on the repository that the remote's URL leads to, or on GH_REPO if that is
// set, as [HOST/]OWNER/REPO. For a private repository it needs a token that can read
// pull requests, in TRIB_ADAPTER_GITHUB_TOKEN, GH_TOKEN or GITHUB_TOKEN.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

// perPage is the most that GitHub gives at once.
const perPage = 100

// pull is the part of a pull request that matters here. See
// https://docs.github.com/en/rest/pulls/pulls.
type pull struct {
	Head, Base struct {
		Ref  string
		Repo *struct { // null if someone deleted their fork
			FullName string `json:"full_name"`
		}
	}
	// Stack is there if the pull request is in one of GitHub's stacks.
	Stack *struct{ Number int }
}

func main() { adapter.Stacks(stacks) }

func stacks(ctx context.Context, req adapter.StacksRequest) (a adapter.StacksAnswer, err error) {
	repo := os.Getenv("GH_REPO")
	if repo == "" {
		out, err := exec.CommandContext(ctx, "git", "remote", "get-url", req.Remote).Output()
		if err != nil {
			return a, fmt.Errorf("finding the URL of %s: %w", req.Remote, err)
		}
		if repo, err = parseRemote(strings.TrimSpace(string(out))); err != nil {
			return a, err
		}
	}
	api, err := apiURL(repo)
	if err != nil {
		return a, err
	}
	token := cmp.Or(os.Getenv(adapter.PrivatePrefix+"GITHUB_TOKEN"), os.Getenv("GH_TOKEN"), os.Getenv("GITHUB_TOKEN"))
	pulls, err := openPulls(ctx, api, token)
	if err != nil {
		return a, err
	}
	return adapter.StacksAnswer{Branches: stacked(pulls, req.Branches)}, nil
}

// stacked returns the base of each branch's pull request. If a branch has several, the
// one in a stack counts, or else the newest.
func stacked(pulls []pull, branches []string) []adapter.StackedBranch {
	var found []adapter.StackedBranch
	for _, name := range branches {
		var on *pull
		for i, p := range pulls {
			// A fork can have a branch of the same name.
			if p.Head.Ref != name || p.Head.Repo == nil || p.Base.Repo == nil || p.Head.Repo.FullName != p.Base.Repo.FullName {
				continue
			}
			if on == nil || on.Stack == nil && p.Stack != nil {
				on = &pulls[i]
			}
		}
		if on != nil {
			found = append(found, adapter.StackedBranch{Name: name, On: on.Base.Ref})
		}
	}
	return found
}

// parseRemote returns the repository that a git URL leads to, as HOST/OWNER/REPO.
func parseRemote(remote string) (string, error) {
	host, path := "", ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if before, after, ok := strings.Cut(remote, ":"); ok && !strings.Contains(before, "/") {
		host, path = before[strings.LastIndex(before, "@")+1:], after // git@github.com:owner/repo.git
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || strings.Count(path, "/") != 1 {
		return "", errors.New("the remote doesn't look like a repository on GitHub; set GH_REPO to OWNER/REPO")
	}
	return host + "/" + path, nil
}

// apiURL returns where the API describes a repository.
func apiURL(repo string) (string, error) {
	parts := strings.Split(repo, "/")
	if len(parts) == 2 {
		parts = slices.Insert(parts, 0, "github.com")
	}
	if len(parts) != 3 || slices.Contains(parts, "") {
		return "", fmt.Errorf("%q isn't a repository, as [HOST/]OWNER/REPO", repo)
	}
	base := "https://" + parts[0] + "/api/v3"
	if parts[0] == "github.com" || parts[0] == "ssh.github.com" {
		base = "https://api.github.com"
	}
	return base + "/repos/" + url.PathEscape(parts[1]) + "/" + url.PathEscape(parts[2]), nil
}

// openPulls returns every open pull request, newest first.
func openPulls(ctx context.Context, api, token string) (all []pull, err error) {
	client := &http.Client{Timeout: 15 * time.Second}
	for page := 1; ; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/pulls?state=open&per_page=%d&page=%d", api, perPage, page), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			var problem struct{ Message string }
			json.Unmarshal(body, &problem)
			return nil, fmt.Errorf("GitHub answered %s: %s", res.Status, cmp.Or(problem.Message, "no reason given"))
		}
		var some []pull
		if err := json.Unmarshal(body, &some); err != nil {
			return nil, fmt.Errorf("reading what GitHub answered: %w", err)
		}
		all = append(all, some...)
		if len(some) < perPage {
			return all, nil
		}
	}
}
