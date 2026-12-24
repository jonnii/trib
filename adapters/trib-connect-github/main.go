// Command trib-connect-github lets trib host reach repositories on GitHub, by having a person
// make a GitHub App of their own there with two clicks. See
// https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest.
package main

import (
	"cmp"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

func main() {
	a := app{api: "https://api.github.com"}
	adapter.Connector{Connect: connect, Connected: a.connected, Repositories: a.repositories, Access: a.access, Which: which}.Main()
}

// kept is what this needs to remember about the app.
type kept struct {
	ID     int64  `json:"id"`
	Key    string `json:"key"` // its private key, as PEM
	Secret string `json:"secret"`
}

// permissions are what trib does on GitHub: it moves tags, lands work, and looks at pull
// requests, comments on them included. Landing work that changes GitHub's own workflows takes
// a permission for that.
var permissions = map[string]string{"contents": "write", "workflows": "write", "pull_requests": "read", "issues": "read", "metadata": "read"}

var ownerName = regexp.MustCompile(`^[A-Za-z0-9](-?[A-Za-z0-9])*$`)

func connect(_ context.Context, q adapter.ConnectRequest) (a adapter.ConnectAnswer, err error) {
	home, err := url.Parse(q.Home)
	if err != nil {
		return a, err
	}
	manifest := map[string]any{
		// Names of apps are unique on all of GitHub, and people can still change this one.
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
		return a, err
	}
	at := "https://github.com/settings/apps/new"
	if q.Owner != "" {
		if !ownerName.MatchString(q.Owner) {
			return a, fmt.Errorf("%q isn't the name of an organization", q.Owner)
		}
		at = "https://github.com/organizations/" + q.Owner + "/settings/apps/new"
	}
	return adapter.ConnectAnswer{Tool: "GitHub", Action: at + "?state=" + url.QueryEscape(q.State), Fields: map[string]string{"manifest": string(data)}}, nil
}

func local(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || !strings.Contains(host, ".") && err != nil || err == nil && (ip.IsLoopback() || ip.IsPrivate())
}

// app asks GitHub's API.
type app struct{ api string }

func (a app) at(token string) github.Repo { return github.Repo{API: a.api, Token: token} }

func (a app) connected(ctx context.Context, q adapter.ConnectedRequest) (answer adapter.ConnectedAnswer, err error) {
	code := q.Query["code"]
	if code == "" {
		return answer, errors.New("GitHub sent no code, so try again")
	}
	var made struct {
		ID      int64
		Name    string
		PEM     string
		Secret  string `json:"webhook_secret"`
		HTMLURL string `json:"html_url"`
		Owner   struct{ Login string }
	}
	if err := a.at("").Send(ctx, http.MethodPost, "/app-manifests/"+url.PathEscape(code)+"/conversions", nil, &made); err != nil {
		return answer, fmt.Errorf("GitHub didn't make the app: %w", err)
	}
	k := kept{made.ID, made.PEM, made.Secret}
	if _, err := k.signed(time.Now()); err != nil {
		return answer, err
	}
	data, err := json.Marshal(k)
	return adapter.ConnectedAnswer{Name: cmp.Or(made.Owner.Login, made.Name), Manage: made.HTMLURL + "/installations/new", Kept: data}, err
}

// signed makes the token that shows GitHub that this is the app, for the next minutes. See
// https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-json-web-token-jwt-for-a-github-app.
func (k kept) signed(now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(k.Key))
	if block == nil {
		return "", errors.New("the app's key can't be read")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		other, err2 := x509.ParsePKCS8PrivateKey(block.Bytes)
		var ok bool
		if key, ok = other.(*rsa.PrivateKey); err2 != nil || !ok {
			return "", errors.New("the app's key can't be read") // and an error could show some of it
		}
	}
	part := base64.RawURLEncoding.EncodeToString
	claims := fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":"%d"}`, now.Add(-time.Minute).Unix(), now.Add(8*time.Minute).Unix(), k.ID)
	text := part([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + part([]byte(claims))
	sum := sha256.Sum256([]byte(text))
	signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
	return text + "." + part(signature), err
}

func (a app) open(data json.RawMessage) (k kept, as github.Repo, err error) {
	if err := json.Unmarshal(data, &k); err != nil {
		return k, as, errors.New("what trib kept about the app can't be read")
	}
	token, err := k.signed(time.Now())
	return k, a.at(token), err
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
		for page := 1; ; page++ {
			var some struct {
				Repositories []struct {
					FullName string `json:"full_name"`
					CloneURL string `json:"clone_url"`
					Archived bool
				}
			}
			if err := a.at(to.Token).Get(ctx, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), &some); err != nil {
				return answer, err
			}
			for _, r := range some.Repositories {
				if !r.Archived {
					answer.Repositories = append(answer.Repositories, adapter.Repository{Name: r.FullName, URL: r.CloneURL})
				}
			}
			if len(some.Repositories) < 100 {
				break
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
	if err != nil || u.Scheme != "https" || u.Hostname() != "github.com" {
		return answer, fmt.Errorf("%s isn't on github.com", q.URL)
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
