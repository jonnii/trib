package adapter

import (
	"context"
	"errors"
	"fmt"
)

// An adapter of the kind people lets a person sign in to trib's page with the account they
// have at the team's tool. It says who somebody is and what they can do in the repository.
// What that lets them do on the page is up to trib.

// SignInRequest asks where to send a person who wants to sign in. trib also asks this when
// it starts, to find out whether the adapter has its settings.
type SignInRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"` // "sign-in"
	// Back is where the tool has to send that person afterwards, with State.
	Back  string `json:"back"`
	State string `json:"state"`
	// Challenge is the SHA-256 of a secret that trib gives in SignedInRequest, as in PKCE.
	Challenge string `json:"challenge"`
}

type SignInAnswer struct {
	Tool string `json:"tool"` // its name, for people
	URL  string `json:"url"`
}

// SignedInRequest has what the person came back with. trib has looked at the state.
type SignedInRequest struct {
	Version  int               `json:"version"`
	Ask      string            `json:"ask"` // "signed-in"
	Query    map[string]string `json:"query"`
	Back     string            `json:"back"`
	Verifier string            `json:"verifier"` // what Challenge was made from
}

// SignedInAnswer is who that is.
type SignedInAnswer struct {
	ID   string `json:"id"`   // stays the same if they change their name
	Name string `json:"name"` // of the account
}

// PersonRequest asks what somebody can do in the repository now. The adapter runs in a clone.
type PersonRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`    // "person"
	Remote  string `json:"remote"` // git's name for where the branches are, such as origin
	ID      string `json:"id"`
	Name    string `json:"name"`
}

// PersonAnswer says that. If the name belongs to another account now, they can do nothing.
type PersonAnswer struct {
	Can string `json:"can"` // CanNothing, CanRead or CanPush
	// Public says that anyone can read the repository, so that reading it means nothing.
	Public *bool `json:"public"`
}

const (
	CanNothing = "nothing"
	CanRead    = "read"
	CanPush    = "push"
)

// People is an adapter of the kind people.
type People struct {
	SignIn   func(context.Context, SignInRequest) (SignInAnswer, error)
	SignedIn func(context.Context, SignedInRequest) (SignedInAnswer, error)
	Person   func(context.Context, PersonRequest) (PersonAnswer, error)
}

// Main is the main function of the adapter.
func (p People) Main() {
	run(func(ctx context.Context) error {
		return oneOf(ctx, on("sign-in", p.SignIn), on("signed-in", p.SignedIn), on("person", p.Person))
	})
}

func (SignInAnswer) needs() string   { return "url" }
func (SignedInAnswer) needs() string { return "id" }
func (PersonAnswer) needs() string   { return "can" }

func (a SignInAnswer) check() error {
	if a.Tool == "" {
		return errors.New("it doesn't say which tool it is for")
	}
	return checkWeb(a.URL)
}

func (a SignedInAnswer) check() error {
	if a.ID == "" || a.Name == "" {
		return errors.New("it doesn't say who that is")
	}
	return nil
}

func (a PersonAnswer) check() error {
	switch {
	case a.Can != CanNothing && a.Can != CanRead && a.Can != CanPush:
		return fmt.Errorf("it says %q, which isn't %s, %s or %s", a.Can, CanNothing, CanRead, CanPush)
	case a.Public == nil:
		return errors.New("it doesn't say whether the repository is public")
	}
	return nil
}
