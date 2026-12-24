package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/engine"
)

// Connection is an account whose repositories the host can reach. An adapter set it up.
type Connection struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Manage string `json:"manage"` // where a person chooses the repositories
	// Kept is what the adapter needs. It has keys, so it never leaves this machine.
	Kept json.RawMessage `json:"kept"`
}

const (
	// askLimit is how long the adapter gets to answer.
	askLimit = 40 * time.Second
	// connectWithin is how long a person has to connect an account.
	connectWithin = time.Hour
	// early is how long before a login ends the host gets the next one, and tryAgain how long
	// it waits if that fails.
	early, tryAgain = 20 * time.Minute, time.Minute
	// longestHook is how long something from the tool can be.
	longestHook = 2 << 20
	// hooksAtOnce is how many of those are looked at at the same time. Anyone can send some.
	hooksAtOnce = 4
)

// ask has the adapter answer a question.
func (h *Host) ask(ctx context.Context, question any, answer adapter.Answer) error {
	if h.Connector == "" {
		return errors.New("this trib host has no adapter to connect accounts with")
	}
	input, err := json.Marshal(question)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.Connector)
	cmd.Dir, cmd.Env, cmd.WaitDelay = h.Dir, withoutPasswords(), time.Second
	var said, trouble bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &said, &trouble
	name := filepath.Base(h.Connector)
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("%s didn't answer within %s", name, askLimit)
		}
		return errors.New(firstOf(strings.TrimSpace(trouble.String()), name+": "+err.Error()))
	}
	if err := adapter.Read(said.Bytes(), answer); err != nil {
		return fmt.Errorf("%s gave an answer that isn't right: %w", name, err)
	}
	return nil
}

func (h *Host) connection(id string) *Connection {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.settings.Connections {
		if c.ID == id {
			return &c
		}
	}
	return nil
}

var connectPage = template.Must(template.New("").Parse(`<!DOCTYPE html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<title>Connect {{.Tool}} · trib</title>
<link rel="stylesheet" href="page/page.css">
<link rel="stylesheet" href="host.css">
<header><h1>Connect {{.Tool}}</h1></header>
<main class="connect">
<p>{{.Tool}} makes an app that belongs to {{if .Owner}}{{.Owner}}{{else}}you{{end}}. Then you choose which repositories it can see.
trib keeps its key on this server.</p>
<form method="post" action="{{.Action}}">
{{range $name, $value := .Fields}}<input type="hidden" name="{{$name}}" value="{{$value}}">
{{end}}<button class="go" type="submit">Continue to {{.Tool}}</button>
</form>
<p><a href="./">Back to the projects</a></p>
</main>
</html>
`))

// home is the address that a browser has this page at.
func home(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// connect shows the form that starts it at the tool.
func (h *Host) connect(w http.ResponseWriter, r *http.Request) {
	id, state := strings.ToLower(rand.Text()), rand.Text()
	at := home(r)
	owner := strings.TrimSpace(r.URL.Query().Get("owner"))
	var a adapter.ConnectAnswer
	if err := h.ask(r.Context(), adapter.ConnectRequest{Version: adapter.Version, Ask: "connect", Home: at, Owner: owner,
		Back: at + "/connected", Hook: at + "/hooks/" + id, State: state}, &a); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	h.mu.Lock()
	for state, s := range h.starting {
		if time.Since(s.at) > connectWithin {
			delete(h.starting, state)
		}
	}
	h.starting[state] = start{id: id, at: time.Now()}
	h.mu.Unlock()
	to, _ := url.Parse(a.Action) // which is an address, or there would be no answer
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action https://"+to.Host)
	connectPage.Execute(w, struct {
		adapter.ConnectAnswer
		Owner string
	}{a, owner})
}

// start is a person who went to the tool to connect an account.
type start struct {
	id string
	at time.Time
}

// connected is where the tool sends that person back to.
func (h *Host) connected(w http.ResponseWriter, r *http.Request) {
	query := map[string]string{}
	for name, values := range r.URL.Query() {
		query[name] = values[0]
	}
	h.mu.Lock()
	s, ok := h.starting[query["state"]]
	delete(h.starting, query["state"])
	h.mu.Unlock()
	if !ok || time.Since(s.at) > connectWithin {
		http.Error(w, "this was started somewhere else, or too long ago, so go back to the projects and connect again", http.StatusBadRequest)
		return
	}
	var a adapter.ConnectedAnswer
	if err := h.ask(r.Context(), adapter.ConnectedRequest{Version: adapter.Version, Ask: "connected", Query: query}, &a); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	h.mu.Lock()
	next := h.settings
	next.Connections = append(slices.Clone(next.Connections), Connection{ID: s.id, Name: a.Name, Manage: a.Manage, Kept: a.Kept})
	err := h.save(next)
	if err == nil {
		h.settings = next
	}
	h.mu.Unlock()
	if err != nil {
		http.Error(w, "couldn't keep the connection: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, a.Manage, http.StatusSeeOther)
}

// ConnectionStatus is what the page shows about a connection.
type ConnectionStatus struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Manage       string               `json:"manage"`
	Repositories []adapter.Repository `json:"repositories"`
	Problem      string               `json:"problem,omitempty"`
}

func (h *Host) connections(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	all := slices.Clone(h.settings.Connections)
	h.mu.Unlock()
	answer := struct {
		Can         bool               `json:"can"` // connect another one
		Connections []ConnectionStatus `json:"connections"`
	}{h.Connector != "", []ConnectionStatus{}}
	for _, c := range all {
		s := ConnectionStatus{ID: c.ID, Name: c.Name, Manage: c.Manage, Repositories: []adapter.Repository{}}
		var a adapter.RepositoriesAnswer
		if err := h.ask(r.Context(), adapter.RepositoriesRequest{Version: adapter.Version, Ask: "repositories", Kept: c.Kept}, &a); err != nil {
			s.Problem = err.Error()
		} else {
			s.Repositories = a.Repositories
		}
		answer.Connections = append(answer.Connections, s)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(answer)
}

// Disconnect forgets a connection that no project uses.
func (h *Host) Disconnect(id string) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.settings.Projects {
		if p.Connection == id {
			return fmt.Errorf("%s still uses this connection, so remove that first", p.Name)
		}
	}
	next := h.settings
	next.Connections = slices.DeleteFunc(slices.Clone(next.Connections), func(c Connection) bool { return c.ID == id })
	if err := h.save(next); err != nil {
		return err
	}
	h.settings = next
	return nil
}

// login is how a project's programs get into its repository.
type login struct {
	file string // has the password
	user string
	ends time.Time
	env  []string // for the project's adapters
}

func (h *Host) loginFile(name string) string { return filepath.Join(h.Dir, "logins", name) }

// logIn gets a login for a project that has a connection, and otherwise nothing.
func (h *Host) logIn(ctx context.Context, p Project) (*login, error) {
	if p.Connection == "" {
		return nil, nil
	}
	c := h.connection(p.Connection)
	if c == nil {
		return nil, errors.New("its connection is gone")
	}
	var a adapter.AccessAnswer
	if err := h.ask(ctx, adapter.AccessRequest{Version: adapter.Version, Ask: "access", Kept: c.Kept, URL: p.URL}, &a); err != nil {
		return nil, err
	}
	l := &login{file: h.loginFile(p.Name), user: a.User, ends: a.Ends}
	if err := os.MkdirAll(filepath.Dir(l.file), 0o700); err != nil {
		return nil, err
	}
	if err := replace(l.file, []byte(a.Password+"\n")); err != nil {
		return nil, err
	}
	if a.PasswordFile != "" {
		l.env = append(l.env, a.PasswordFile+"="+l.file)
	}
	for name, value := range a.Env {
		l.env = append(l.env, name+"="+value)
	}
	return l, nil
}

// helper is the credential.helper that gives git the login as it is then.
func (l *login) helper() string {
	quoted := "'" + strings.ReplaceAll(l.file, "'", `'\''`) + "'"
	return fmt.Sprintf(`!f() { if test "$1" = get; then printf 'username=%%s\npassword=%%s\n' %s "$(cat %s)"; fi; }; f`, l.user, quoted)
}

// renew keeps a login working until ctx is cancelled.
func (h *Host) renew(ctx context.Context, p Project, l *login) {
	for {
		wait := max(time.Until(l.ends.Add(-early)), tryAgain)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if next, err := h.logIn(ctx, p); err == nil {
			l = next
		} else if ctx.Err() == nil {
			fmt.Fprintf(h.out.of(p.Name), "couldn't renew the login, which works until %s: %v\n", l.ends.Format(time.TimeOnly), err)
		}
	}
}

// hook passes on what the tool sends to the project that it is about. That one looks at the
// signature again.
func (h *Host) hook(w http.ResponseWriter, r *http.Request) {
	select {
	case h.hooks <- struct{}{}:
		defer func() { <-h.hooks }()
	default:
		http.Error(w, "too busy", http.StatusServiceUnavailable)
		return
	}
	c := h.connection(r.PathValue("id"))
	if c == nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, longestHook))
	if err != nil {
		http.Error(w, "can't read that", http.StatusRequestEntityTooLarge)
		return
	}
	headers := map[string]string{}
	for name, values := range r.Header {
		if name = strings.ToLower(name); name != "authorization" && name != "cookie" {
			headers[name] = values[0]
		}
	}
	var a adapter.WhichAnswer
	if err := h.ask(r.Context(), adapter.WhichRequest{Version: adapter.Version, Ask: "which", Kept: c.Kept, Headers: headers, Body: body}, &a); err != nil {
		fmt.Fprintf(h.out.of("host"), "can't read what came from %s: %v\n", c.Name, err)
		http.Error(w, "can't read that", http.StatusBadGateway)
		return
	}
	if a.Refused {
		http.Error(w, "wrong or missing signature", http.StatusUnauthorized)
		return
	}
	for _, p := range h.Projects() {
		if p.Connection != c.ID || a.URL == "" || !sameRepository(p.URL, a.URL) {
			continue
		}
		if run := h.runner(p.Name); run != nil {
			if page, _, problem := run.at(); page != "" {
				r.URL.Path, r.Body = "/p/"+p.Name+"/hooks/forge", io.NopCloser(bytes.NewReader(body))
				h.pass(w, r, page, problem, func(out *http.Request) { out.Header.Del("Authorization") })
				return
			}
		}
	}
	w.WriteHeader(http.StatusNoContent) // about one that trib doesn't look after
}

func sameRepository(a, b string) bool {
	plain := func(s string) string { return strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(s), "/"), ".git") }
	return plain(a) == plain(b)
}

// withoutPasswords is this program's environment for the ones that it starts.
func withoutPasswords() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == engine.PasswordVariable || name == engine.WorkPasswordVariable || name == engine.MetricsTokenVariable
	})
}

// replace writes a file that only its owner can read, so that a crash leaves either the old
// or the new one.
func replace(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), "."+filepath.Base(name)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
