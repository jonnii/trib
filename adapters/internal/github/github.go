// Package github reads what the adapters for GitHub need from its REST API.
package github

import (
	"bytes"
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
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

// perPage is the most that GitHub gives at once.
const perPage = 100

const (
	// WebhookVariable has what GitHub signs its webhooks with.
	WebhookVariable = adapter.PrivatePrefix + "GITHUB_WEBHOOK_SECRET"
	// TokenFileVariable names a file with a token, which somebody else keeps up to date.
	TokenFileVariable = adapter.PrivatePrefix + "GITHUB_TOKEN_FILE"
)

// ErrNotFound is GitHub's answer for what isn't there, or what the token can't see.
var ErrNotFound = errors.New("not found")

// Repo is a repository on GitHub.
type Repo struct {
	API   string // where the API describes it
	Token string // may be empty for a public one
}

// Pull is the part of a pull request that adapters use. See
// https://docs.github.com/en/rest/pulls/pulls.
type Pull struct {
	Number  int
	Title   string
	HTMLURL string `json:"html_url"`
	Draft   bool
	User    *User
	Head    End
	Base    End
	Closed  time.Time `json:"closed_at"` // these two are null until then
	Merged  time.Time `json:"merged_at"`
	// Stack is there if the pull request is in one of GitHub's stacks.
	Stack *struct{ Number int }
}

// End is a branch that a pull request goes from or to.
type End struct {
	SHA  string
	Ref  string
	Repo *struct { // null if someone deleted their fork
		FullName string `json:"full_name"`
	}
}

// User is an account. It is null in GitHub's answers once it is deleted.
type User struct{ Login, Type string }

// Open finds the repository that the remote's URL leads to, or GH_REPO if that is set,
// as [HOST/]OWNER/REPO.
func Open(ctx context.Context, remote string) (Repo, error) {
	name := os.Getenv("GH_REPO")
	if name == "" {
		out, err := exec.CommandContext(ctx, "git", "remote", "get-url", remote).Output()
		if err != nil {
			return Repo{}, fmt.Errorf("finding the URL of %s: %w", remote, err)
		}
		if name, err = parseRemote(strings.TrimSpace(string(out))); err != nil {
			return Repo{}, err
		}
	}
	api, err := apiURL(name)
	if file := os.Getenv(TokenFileVariable); file != "" && err == nil {
		token, err := os.ReadFile(file)
		return Repo{API: api, Token: strings.TrimSpace(string(token))}, err
	}
	return Repo{API: api, Token: cmp.Or(os.Getenv(adapter.PrivatePrefix+"GITHUB_TOKEN"), os.Getenv("GH_TOKEN"), os.Getenv("GITHUB_TOKEN"))}, err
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

// Of returns the pull requests from a branch of the repository itself. A fork can have a
// branch of the same name.
func Of(pulls []Pull, branch string) (found []Pull) {
	for _, p := range pulls {
		if p.Head.Ref == branch && p.Head.Repo != nil && p.Base.Repo != nil && p.Head.Repo.FullName == p.Base.Repo.FullName {
			found = append(found, p)
		}
	}
	return found
}

// OpenPulls returns every open pull request, newest first.
func (r Repo) OpenPulls(ctx context.Context) ([]Pull, error) {
	return List[Pull](ctx, r, "/pulls?state=open")
}

// ClosedPulls returns the pull requests that something happened to last, of those that are
// closed. There can be thousands, so it leaves out older ones.
func (r Repo) ClosedPulls(ctx context.Context) (last []Pull, err error) {
	return last, r.Get(ctx, fmt.Sprintf("/pulls?state=closed&sort=updated&direction=desc&per_page=%d", perPage), &last)
}

// List returns everything on all pages of a list. Its path is within the repository.
func List[T any](ctx context.Context, r Repo, path string) ([]T, error) {
	return listPages(ctx, r, path, func(items []T) []T { return items })
}

// InstallationRepository is the part of an installed repository used by connect.
type InstallationRepository struct {
	FullName string `json:"full_name"`
	CloneURL string `json:"clone_url"`
	Archived bool
}

func (r Repo) InstallationRepositories(ctx context.Context) ([]InstallationRepository, error) {
	type page struct{ Repositories []InstallationRepository }
	return listPages(ctx, r, "/installation/repositories", func(p page) []InstallationRepository { return p.Repositories })
}

// GitHub returns either a bare array or a page with a named collection.
func listPages[P, T any](ctx context.Context, r Repo, path string, items func(P) []T) (all []T, err error) {
	u, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	query := u.Query()
	query.Set("per_page", strconv.Itoa(perPage))
	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		u.RawQuery = query.Encode()
		var response P
		if err := r.Get(ctx, u.String(), &response); err != nil {
			return nil, err
		}
		some := items(response)
		all = append(all, some...)
		if len(some) < perPage {
			return all, nil
		}
	}
}

var client = &http.Client{Timeout: 15 * time.Second}

// OpenAs is Open for something that takes the access of whoever runs this. Without a token in
// the environment, it uses the one of GitHub's own command, gh.
func OpenAs(ctx context.Context, remote string) (Repo, error) {
	r, err := Open(ctx, remote)
	if err == nil && r.Token == "" {
		u, _ := url.Parse(r.API)
		host := u.Hostname()
		if host == "api.github.com" {
			host = "github.com"
		}
		out, _ := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", host).Output()
		if r.Token = strings.TrimSpace(string(out)); r.Token == "" {
			err = errors.New("this changes pull requests on GitHub, so sign in with gh auth login, or set GH_TOKEN")
		}
	}
	return r, err
}

// Get reads one answer.
func (r Repo) Get(ctx context.Context, path string, into any) error {
	return r.Send(ctx, http.MethodGet, path, nil, into)
}

// Send makes a request that can change something. Both what it sends and where the answer
// goes can be nil.
func (r Repo) Send(ctx context.Context, method, path string, what, into any) error {
	var data io.Reader
	if what != nil {
		body, err := json.Marshal(what)
		if err != nil {
			return err
		}
		data = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.API+path, data)
	if err != nil {
		return err
	}
	if what != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if r.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.Token)
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var problem struct {
			Message string
			Errors  []json.RawMessage // each is a text, or has one in message
		}
		json.Unmarshal(body, &problem)
		said := []string{cmp.Or(problem.Message, "no reason given")}
		for _, e := range problem.Errors {
			var more struct{ Message string }
			if json.Unmarshal(e, &more) != nil {
				json.Unmarshal(e, &more.Message)
			}
			if more.Message != "" {
				said = append(said, more.Message)
			}
		}
		err := fmt.Errorf("GitHub answered %s: %s", res.Status, strings.Join(said, ": "))
		if res.StatusCode == http.StatusNotFound {
			err = fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return err
	}
	if into == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("reading what GitHub answered: %w", err)
	}
	return nil
}
