package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// An adapter of the kind connect lets trib host reach a team's repositories, so that nobody
// has to make keys by hand. It remembers nothing itself: what it needs later goes into
// Kept, which trib host stores and hands back with each request. Only trib host and the
// adapter ever see that.

// ConnectRequest asks where to send a person who wants to connect their account.
type ConnectRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"` // "connect"
	Home    string `json:"home"`
	// Owner is the organization that the repositories belong to, or empty for the person's own.
	Owner string `json:"owner,omitempty"`
	// Back is where the tool has to send that person afterwards, and Hook where it can say
	// that something changed. State has to come back with them.
	Back  string `json:"back"`
	Hook  string `json:"hook"`
	State string `json:"state"`
}

// ConnectAnswer is a form that the person's browser sends to the tool.
type ConnectAnswer struct {
	Tool   string            `json:"tool"`   // its name, for people
	Action string            `json:"action"` // where the form goes
	Fields map[string]string `json:"fields,omitempty"`
}

// ConnectedRequest has what the person came back with.
type ConnectedRequest struct {
	Version int               `json:"version"`
	Ask     string            `json:"ask"` // "connected"
	Query   map[string]string `json:"query"`
}

// ConnectedAnswer is what to remember.
type ConnectedAnswer struct {
	Name   string          `json:"name"`   // of the connection, for people
	Manage string          `json:"manage"` // where a person chooses the repositories
	Kept   json.RawMessage `json:"kept"`
}

// RepositoriesRequest asks which repositories a connection reaches.
type RepositoriesRequest struct {
	Version int             `json:"version"`
	Ask     string          `json:"ask"` // "repositories"
	Kept    json.RawMessage `json:"kept"`
}

type RepositoriesAnswer struct {
	Repositories []Repository `json:"repositories"`
}

type Repository struct {
	Name string `json:"name"` // for people
	URL  string `json:"url"`  // to clone, over https
}

// AccessRequest asks for a login to one repository. trib host asks again before it ends.
type AccessRequest struct {
	Version int             `json:"version"`
	Ask     string          `json:"ask"` // "access"
	Kept    json.RawMessage `json:"kept"`
	URL     string          `json:"url"`
}

// AccessAnswer is that login, as git needs it.
type AccessAnswer struct {
	User     string    `json:"user"`
	Password string    `json:"password"`
	Ends     time.Time `json:"ends"`
	// The team's other adapters can use it too. PasswordFile names the variable that tells them
	// which file has the password, and Env has more variables. All begin with PrivatePrefix.
	PasswordFile string            `json:"password_file,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
}

// WhichRequest asks which repository something sent to Hook is about.
type WhichRequest struct {
	Version int               `json:"version"`
	Ask     string            `json:"ask"` // "which"
	Kept    json.RawMessage   `json:"kept"`
	Headers map[string]string `json:"headers"` // their names are in lower case
	Body    []byte            `json:"body"`    // in base64
}

type WhichAnswer struct {
	Refused bool   `json:"refused,omitempty"` // it isn't from the tool
	URL     string `json:"url"`               // empty if it is about none
}

// Connector is an adapter of the kind connect.
type Connector struct {
	Connect      func(context.Context, ConnectRequest) (ConnectAnswer, error)
	Connected    func(context.Context, ConnectedRequest) (ConnectedAnswer, error)
	Repositories func(context.Context, RepositoriesRequest) (RepositoriesAnswer, error)
	Access       func(context.Context, AccessRequest) (AccessAnswer, error)
	Which        func(context.Context, WhichRequest) (WhichAnswer, error)
}

// Main is the main function of the adapter.
func (c Connector) Main() {
	run(func(ctx context.Context) error {
		return oneOf(ctx, on("connect", c.Connect), on("connected", c.Connected), on("repositories", c.Repositories), on("access", c.Access), on("which", c.Which))
	})
}

func (ConnectAnswer) needs() string      { return "action" }
func (ConnectedAnswer) needs() string    { return "kept" }
func (RepositoriesAnswer) needs() string { return "repositories" }
func (AccessAnswer) needs() string       { return "password" }
func (WhichAnswer) needs() string        { return "" }

func (a ConnectAnswer) check() error {
	if a.Tool == "" {
		return errors.New("it doesn't say which tool it is for")
	}
	return checkWeb(a.Action)
}

func (a ConnectedAnswer) check() error {
	if a.Name == "" {
		return errors.New("the connection has no name")
	}
	return checkWeb(a.Manage)
}

func (a RepositoriesAnswer) check() error {
	for _, r := range a.Repositories {
		if r.Name == "" {
			return errors.New("a repository has no name")
		}
		if err := checkWeb(r.URL); err != nil {
			return err
		}
	}
	return nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

func (a AccessAnswer) check() error {
	if !plainWord.MatchString(a.User) || strings.ContainsFunc(a.Password, func(r rune) bool { return r <= ' ' || r > '~' }) || a.Password == "" {
		return errors.New("git can't use its login")
	}
	names := []string{}
	if a.PasswordFile != "" {
		names = append(names, a.PasswordFile)
	}
	for name := range a.Env {
		names = append(names, name)
	}
	for _, name := range names {
		if !strings.HasPrefix(name, PrivatePrefix) {
			return fmt.Errorf("the variable %s doesn't begin with %s", name, PrivatePrefix)
		}
	}
	return nil
}

func (a WhichAnswer) check() error { return nil }

func checkWeb(address string) error {
	if u, err := url.Parse(address); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%q isn't an address that begins with https://", address)
	}
	return nil
}
