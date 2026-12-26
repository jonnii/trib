// Command trib-connect-github lets trib host reach repositories on GitHub, by having a person
// make a GitHub App of their own there with two clicks. See
// https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest.
package main

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

func main() {
	a := app{github.Host, github.At}
	adapter.Connector{Connect: a.connect, Connected: a.connected, Repositories: a.repositories, Access: a.access, Which: which}.Main()
}

// kept is what this needs to remember about the app.
type kept struct {
	ID     int64  `json:"id"`
	Key    string `json:"key"` // its private key, as PEM
	Secret string `json:"secret"`
	// Host is where the app is. It is empty for github.com, and stays the same for an app if the
	// setting changes, so that its key never goes to another server.
	Host string `json:"host,omitempty"`
}

// permissions are what trib does on GitHub: it moves tags, lands work, and looks at pull
// requests, comments on them included. Landing work that changes GitHub's own workflows takes
// a permission for that.
var permissions = map[string]string{"contents": "write", "workflows": "write", "pull_requests": "read", "issues": "read", "metadata": "read"}

var ownerName = regexp.MustCompile(`^[A-Za-z0-9](-?[A-Za-z0-9])*$`)

func (a app) connect(_ context.Context, q adapter.ConnectRequest) (answer adapter.ConnectAnswer, err error) {
	site, err := a.site()
	if err != nil {
		return answer, err
	}
	home, err := url.Parse(q.Home)
	if err != nil {
		return answer, err
	}
	manifest := map[string]any{
		// Names of apps are unique on all of a GitHub, and people can still change this one.
		"name":                "trib " + strings.ToLower(rand.Text()[:6]),
		"url":                 q.Home,
		"redirect_url":        q.Back,
		"description":         "Lets trib check and land work",
		"public":              false,
		"default_permissions": permissions,
	}
	// Without an address that GitHub can reach, trib finds out what is new by itself.
	if home.Scheme == "https" && !local(home.Hostname()) {
		manifest["hook_attributes"] = map[string]any{"url": q.Hook, "active": true}
		manifest["default_events"] = []string{"push", "pull_request", "pull_request_review", "issue_comment"}
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return answer, err
	}
	at := site.Web + "/settings/apps/new"
	if q.Owner != "" {
		if !ownerName.MatchString(q.Owner) {
			return answer, fmt.Errorf("%q isn't the name of an organization", q.Owner)
		}
		at = site.Web + "/organizations/" + q.Owner + "/settings/apps/new"
	}
	return adapter.ConnectAnswer{Tool: "GitHub", Action: at + "?state=" + url.QueryEscape(q.State), Fields: map[string]string{"manifest": string(data)}}, nil
}

func local(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || !strings.Contains(host, ".") && err != nil || err == nil && (ip.IsLoopback() || ip.IsPrivate())
}

// app asks GitHub's API.
type app struct {
	site func() (github.Site, error) // where new apps are made
	at   func(host string) github.Site
}

// host is where an app is that trib already has.
func (k kept) host() string { return cmp.Or(k.Host, github.Com) }

func (a app) connected(ctx context.Context, q adapter.ConnectedRequest) (answer adapter.ConnectedAnswer, err error) {
	code := q.Query["code"]
	if code == "" {
		return answer, errors.New("GitHub sent no code, so try again")
	}
	site, err := a.site()
	if err != nil {
		return answer, err
	}
	var made struct {
		ID      int64
		Name    string
		PEM     string
		Secret  string `json:"webhook_secret"`
		HTMLURL string `json:"html_url"`
		Owner   struct{ Login string }
	}
	if err := (github.Repo{API: site.API}).Send(ctx, http.MethodPost, "/app-manifests/"+url.PathEscape(code)+"/conversions", nil, &made); err != nil {
		return answer, fmt.Errorf("GitHub didn't make the app: %w", err)
	}
	k := kept{ID: made.ID, Key: made.PEM, Secret: made.Secret}
	if site.Host != github.Com {
		k.Host = site.Host
	}
	if _, err := k.signed(time.Now()); err != nil {
		return answer, err
	}
	data, err := json.Marshal(k)
	return adapter.ConnectedAnswer{Name: cmp.Or(made.Owner.Login, made.Name), Manage: made.HTMLURL + "/installations/new", Kept: data}, err
}

// signed makes the token that shows GitHub that this is the app.
func (k kept) signed(now time.Time) (string, error) {
	return github.SignApp(strconv.FormatInt(k.ID, 10), k.Key, now)
}

func (a app) open(data json.RawMessage) (k kept, as github.Repo, err error) {
	if err := json.Unmarshal(data, &k); err != nil {
		return k, as, errors.New("what trib kept about the app can't be read")
	}
	token, err := k.signed(time.Now())
	return k, github.Repo{API: a.at(k.host()).API, Token: token}, err
}

type installation struct {
	ID        int64
	Suspended *time.Time `json:"suspended_at"`
}

type pass struct {
	Token string
	Ends  time.Time `json:"expires_at"`
}

func (a app) repositories(ctx context.Context, q adapter.RepositoriesRequest) (answer adapter.RepositoriesAnswer, err error) {
	_, as, err := a.open(q.Kept)
	if err != nil {
		return answer, err
	}
	places, err := github.List[installation](ctx, as, "/app/installations")
	if err != nil {
		return answer, err
	}
	answer.Repositories = []adapter.Repository{}
	for _, p := range places {
		if p.Suspended != nil {
			continue
		}
		var to pass
		if err := as.Send(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", p.ID), map[string]any{"permissions": map[string]string{"metadata": "read"}}, &to); err != nil {
			return answer, err
		}
		repos, err := (github.Repo{API: as.API, Token: to.Token}).InstallationRepositories(ctx)
		if err != nil {
			return answer, err
		}
		for _, r := range repos {
			if !r.Archived {
				answer.Repositories = append(answer.Repositories, adapter.Repository{Name: r.FullName, URL: r.CloneURL})
			}
		}
	}
	slices.SortFunc(answer.Repositories, func(a, b adapter.Repository) int { return strings.Compare(a.Name, b.Name) })
	return answer, nil
}

// access makes a token for one repository, which works for an hour.
func (a app) access(ctx context.Context, q adapter.AccessRequest) (answer adapter.AccessAnswer, err error) {
	k, as, err := a.open(q.Kept)
	if err != nil {
		return answer, err
	}
	u, err := url.Parse(q.URL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, k.host()) {
		return answer, fmt.Errorf("%s isn't on %s", q.URL, k.host())
	}
	owner, name, ok := strings.Cut(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
	if !ok || strings.Contains(name, "/") {
		return answer, fmt.Errorf("%s isn't a repository", q.URL)
	}
	var place installation
	if err := as.Get(ctx, "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name)+"/installation", &place); errors.Is(err, github.ErrNotFound) {
		return answer, fmt.Errorf("the app on GitHub may not see %s/%s; let it on GitHub", owner, name)
	} else if err != nil {
		return answer, err
	}
	var to pass
	if err := as.Send(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", place.ID), map[string]any{"repositories": []string{name}, "permissions": permissions}, &to); err != nil {
		return answer, err
	}
	return adapter.AccessAnswer{User: "x-access-token", Password: to.Token, Ends: to.Ends,
		PasswordFile: github.TokenFileVariable, Env: map[string]string{github.WebhookVariable: k.Secret}}, nil
}

func which(_ context.Context, q adapter.WhichRequest) (adapter.WhichAnswer, error) {
	var k kept
	if err := json.Unmarshal(q.Kept, &k); err != nil {
		return adapter.WhichAnswer{}, errors.New("what trib kept about the app can't be read")
	}
	mac := hmac.New(sha256.New, []byte(k.Secret))
	mac.Write(q.Body)
	given, err := hex.DecodeString(strings.TrimPrefix(q.Headers["x-hub-signature-256"], "sha256="))
	if err != nil || k.Secret == "" || !hmac.Equal(given, mac.Sum(nil)) {
		return adapter.WhichAnswer{Refused: true}, nil
	}
	var about struct {
		Repository struct {
			CloneURL string `json:"clone_url"`
		}
	}
	err = json.Unmarshal(q.Body, &about)
	return adapter.WhichAnswer{URL: about.Repository.CloneURL}, err
}
