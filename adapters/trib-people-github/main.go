// Command trib-people-github lets people sign in to trib's page with GitHub, through a GitHub
// App that can read nothing but what a repository is called and who may do what there. See
// https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app.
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
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

const (
	idVariable     = adapter.PrivatePrefix + "GITHUB_SIGN_IN_ID"
	secretVariable = adapter.PrivatePrefix + "GITHUB_SIGN_IN_SECRET"
	keyVariable    = adapter.PrivatePrefix + "GITHUB_SIGN_IN_KEY"
)

func main() {
	// The app's secrets go there, so that is a setting and not whatever the remote says.
	host, err := github.Host()
	a := app{Site: host, wrong: err, id: os.Getenv(idVariable), secret: os.Getenv(secretVariable),
		// Some places can only keep a variable of one line.
		key: strings.ReplaceAll(os.Getenv(keyVariable), `\n`, "\n")}
	adapter.People{SignIn: a.signIn, SignedIn: a.signedIn, Person: a.person}.Main()
}

type app struct {
	github.Site
	wrong           error  // with the site
	id, secret, key string // the id is the client id
}

func (a app) ready() error {
	if a.wrong != nil {
		return a.wrong
	}
	for _, v := range []struct{ name, value string }{{idVariable, a.id}, {secretVariable, a.secret}, {keyVariable, a.key}} {
		if v.value == "" {
			return fmt.Errorf("signing in with GitHub needs %s", v.name)
		}
	}
	if _, err := github.SignApp(a.id, a.key, time.Now()); err != nil {
		return fmt.Errorf("%s: %w", keyVariable, err)
	}
	return nil
}

func (a app) signIn(_ context.Context, q adapter.SignInRequest) (adapter.SignInAnswer, error) {
	query := url.Values{"client_id": {a.id}, "redirect_uri": {q.Back}, "state": {q.State},
		"code_challenge": {q.Challenge}, "code_challenge_method": {"S256"}}
	return adapter.SignInAnswer{Tool: "GitHub", URL: a.Web + "/login/oauth/authorize?" + query.Encode()}, a.ready()
}

func (a app) signedIn(ctx context.Context, q adapter.SignedInRequest) (who adapter.SignedInAnswer, err error) {
	if said := q.Query["error"]; said != "" {
		return who, fmt.Errorf("GitHub said: %s", cmp.Or(q.Query["error_description"], said))
	}
	if q.Query["code"] == "" {
		return who, errors.New("GitHub sent no code, so try again")
	}
	token, err := a.token(ctx, url.Values{"client_id": {a.id}, "client_secret": {a.secret}, "code": {q.Query["code"]},
		"redirect_uri": {q.Back}, "code_verifier": {q.Verifier}})
	if err != nil {
		return who, err
	}
	// Nothing keeps this token. All it is for is this question.
	var user struct {
		ID    int64
		Login string
	}
	if err := (github.Repo{API: a.API, Token: token}).Get(ctx, "/user", &user); err != nil {
		return who, err
	}
	if user.ID == 0 {
		return who, errors.New("GitHub didn't say who that is")
	}
	return adapter.SignedInAnswer{ID: strconv.FormatInt(user.ID, 10), Name: user.Login}, nil
}

// token changes a code for a token. GitHub also answers 200 if it doesn't take the code.
func (a app) token(ctx context.Context, form url.Values) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Web+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var said struct {
		Token string `json:"access_token"`
		Error string `json:"error"`
		Why   string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&said); err != nil {
		return "", fmt.Errorf("GitHub answered %s to the code, and not in JSON", res.Status)
	}
	if said.Token == "" {
		return "", fmt.Errorf("GitHub didn't take the code: %s", cmp.Or(said.Why, said.Error, res.Status))
	}
	return said.Token, nil
}

func (a app) person(ctx context.Context, q adapter.PersonRequest) (answer adapter.PersonAnswer, err error) {
	repo, err := github.Open(ctx, q.Remote)
	if err != nil {
		return answer, err
	}
	path, ok := strings.CutPrefix(repo.API, a.API+"/")
	if !ok {
		return answer, fmt.Errorf("people sign in at %s, but the repository isn't there, so set %s to its host", a.Web, github.HostVariable)
	}
	return a.may(ctx, "/"+path, q.ID, q.Name)
}

// may says what an account can do in the repository at a path of the API.
func (a app) may(ctx context.Context, path, id, name string) (answer adapter.PersonAnswer, err error) {
	signed, err := github.SignApp(a.id, a.key, time.Now())
	if err != nil {
		return answer, err
	}
	as := github.Repo{API: a.API, Token: signed}
	var place struct{ ID int64 }
	if err := as.Get(ctx, path+"/installation", &place); errors.Is(err, github.ErrNotFound) {
		return answer, errors.New("the app for signing in isn't installed on this repository, so install it on GitHub")
	} else if err != nil {
		return answer, err
	}
	var to struct{ Token string }
	if err := as.Send(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", place.ID), map[string]any{"permissions": map[string]string{"metadata": "read"}}, &to); err != nil {
		return answer, err
	}
	as.Token = to.Token
	var about struct{ Private *bool }
	if err := as.Get(ctx, path, &about); err != nil {
		return answer, err
	}
	if about.Private == nil {
		return answer, errors.New("GitHub didn't say whether the repository is private")
	}
	public := !*about.Private
	answer = adapter.PersonAnswer{Can: adapter.CanNothing, Public: &public}
	var has struct {
		Permission string
		User       struct{ ID int64 }
	}
	if err := as.Get(ctx, path+"/collaborators/"+url.PathEscape(name)+"/permission", &has); errors.Is(err, github.ErrNotFound) {
		return answer, nil
	} else if err != nil {
		return answer, err
	}
	// Someone else can have taken a name that its owner gave up.
	if strconv.FormatInt(has.User.ID, 10) != id {
		return answer, nil
	}
	switch has.Permission { // maintain is write here, and triage is read
	case "admin", "write":
		answer.Can = adapter.CanPush
	case "read":
		answer.Can = adapter.CanRead
	}
	return answer, nil
}
