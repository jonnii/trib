// Package host runs trib for several projects on one machine, behind one address.
//
// Each project gets a trib watch and a trib serve of its own, as separate programs. So trouble
// with one project leaves the others alone. This package keeps them running, and passes
// requests on to the right one. It never runs a project's checks: workers do, and those only
// get to see their own project.
package host

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/jonnii/trib/internal/config"
)

// Project is a repository that a host looks after.
type Project struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Landing says whether trib lands work there, or only checks what others put on main.
	Landing bool `json:"landing"`
	// Connection is the one that gets into the repository, or empty if git does by itself.
	Connection string `json:"connection,omitempty"`
}

func (p Project) validate() error {
	if !config.ValidName(p.Name) || len(p.Name) > 60 {
		return fmt.Errorf("a project's name must be lowercase letters, digits, - or _, not %q", p.Name)
	}
	if strings.ContainsFunc(p.URL, func(r rune) bool { return r <= ' ' || r == 0x7f }) || strings.HasPrefix(p.URL, "-") {
		return fmt.Errorf("%q isn't the address of a repository", p.URL)
	}
	if filepath.IsAbs(p.URL) {
		return nil
	}
	if u, err := url.Parse(p.URL); err == nil && u.Host != "" && u.Path != "" && slices.Contains([]string{"https", "ssh", "file"}, u.Scheme) {
		if _, secret := u.User.Password(); secret {
			return errors.New("leave the password out of the repository's address, because the page shows that")
		}
		return nil
	}
	if at, path, ok := strings.Cut(p.URL, ":"); ok && at != "" && path != "" && !strings.ContainsAny(at, "/") && !strings.HasPrefix(path, ":") && !strings.HasPrefix(path, "//") {
		return nil // git@example.com:owner/project.git
	}
	return fmt.Errorf("%q isn't the address of a repository, such as https://example.com/you/project.git", p.URL)
}

// Options says how to run a host.
type Options struct {
	Dir      string // where it keeps its settings and clones
	Password string // for the page, or empty if only this machine can reach it
	Out      io.Writer
	// Program is the trib to run for each project.
	Program string
	// Connector is the adapter that connects accounts, or empty if there is none.
	Connector string
}

// settings is what a host remembers, in host.json.
type settings struct {
	// Secret is what the workers' passwords are made from.
	Secret      string       `json:"secret"`
	Projects    []Project    `json:"projects"`
	Connections []Connection `json:"connections,omitempty"`
}

// Host looks after projects.
type Host struct {
	Options
	out *lines
	// within is a password that only the host and the programs it runs know.
	within string

	changing sync.Mutex // held while a project is added, changed or removed
	mu       sync.Mutex
	settings settings
	running  map[string]*runner
	ctx      context.Context  // set once Run has started
	starting map[string]start // people who are connecting an account, by state

	hooks chan struct{} // has a place for each one that is looked at
}

const settingsFile = "host.json"

// Open reads the settings in a folder, or starts with none.
func Open(o Options) (*Host, error) {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	o.Dir = dir
	h := &Host{Options: o, out: &lines{to: o.Out}, within: random(), running: map[string]*runner{},
		starting: map[string]start{}, hooks: make(chan struct{}, hooksAtOnce)}
	data, err := os.ReadFile(filepath.Join(o.Dir, settingsFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		h.settings.Secret = random()
		return h, h.save(h.settings)
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(data, &h.settings); err != nil {
		return nil, fmt.Errorf("reading %s: %w", settingsFile, err)
	}
	if len(h.settings.Secret) < 20 {
		return nil, fmt.Errorf("%s has no secret", settingsFile)
	}
	for _, p := range h.settings.Projects {
		if err := p.validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", settingsFile, err)
		}
	}
	return h, nil
}

func random() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (h *Host) save(s settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return replace(filepath.Join(h.Dir, settingsFile), append(data, '\n'))
}

// WorkPassword is what a project's workers need. It says nothing about another project's.
func (h *Host) WorkPassword(name string) string {
	mac := hmac.New(sha256.New, []byte(h.settings.Secret)) // which never changes
	mac.Write([]byte("work for " + name))
	return hex.EncodeToString(mac.Sum(nil))[:40]
}

// Projects returns all of them, by name.
func (h *Host) Projects() []Project {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.settings.Projects)
}

// ErrOther means that a project's name is taken.
var ErrOther = errors.New("there is another project with that name")

// Put adds a project, or changes whether trib lands work there.
func (h *Host) Put(p Project) error {
	if err := p.validate(); err != nil {
		return err
	}
	h.changing.Lock()
	defer h.changing.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.settings
	if p.Connection != "" && !slices.ContainsFunc(next.Connections, func(c Connection) bool { return c.ID == p.Connection }) {
		return errors.New("there is no such connection")
	}
	next.Projects = slices.Clone(next.Projects)
	if i := slices.IndexFunc(next.Projects, func(o Project) bool { return o.Name == p.Name }); i >= 0 {
		if next.Projects[i].URL != p.URL {
			return fmt.Errorf("%w: %s is %s", ErrOther, p.Name, next.Projects[i].URL)
		}
		if next.Projects[i] == p {
			return nil
		}
		next.Projects[i] = p
	} else {
		next.Projects = append(next.Projects, p)
	}
	slices.SortFunc(next.Projects, func(a, b Project) int { return strings.Compare(a.Name, b.Name) })
	if err := h.save(next); err != nil {
		return err
	}
	h.settings = next
	h.start(p)
	return nil
}

// Drop stops looking after a project. Its clone goes too, which has nothing that the
// repository doesn't.
func (h *Host) Drop(name string) error {
	h.changing.Lock() // or its clone could go after someone added it again
	defer h.changing.Unlock()
	h.mu.Lock()
	next := h.settings
	next.Projects = slices.DeleteFunc(slices.Clone(next.Projects), func(p Project) bool { return p.Name == name })
	if err := h.save(next); err != nil {
		h.mu.Unlock()
		return err
	}
	h.settings = next
	r := h.running[name]
	delete(h.running, name)
	h.mu.Unlock()
	if r != nil {
		r.stop()
	}
	if !config.ValidName(name) {
		return nil // there never was one
	}
	return errors.Join(os.RemoveAll(h.clone(name)), os.RemoveAll(h.loginFile(name)))
}

func (h *Host) clone(name string) string { return filepath.Join(h.Dir, "projects", name) }

// start runs a project the way it is set now. It needs the lock.
func (h *Host) start(p Project) {
	if h.ctx == nil || h.ctx.Err() != nil {
		return // Run starts them all
	}
	before := h.running[p.Name]
	h.running[p.Name] = h.run(h.ctx, p, before)
}

// Run looks after the projects until ctx is cancelled, and then until they have stopped.
func (h *Host) Run(ctx context.Context) {
	h.mu.Lock()
	h.ctx = ctx
	for _, p := range h.settings.Projects {
		h.start(p)
	}
	h.mu.Unlock()
	<-ctx.Done()
	h.mu.Lock()
	all := h.running
	h.running = map[string]*runner{}
	h.mu.Unlock()
	for _, r := range all {
		<-r.done
	}
}

// environment is what the programs get: what this one has, but not its own passwords.
func (h *Host) environment(p Project, l *login) []string {
	env := withoutPasswords()
	if l != nil {
		env = append(env, l.env...)
	}
	return append(env, "TRIB_PASSWORD="+h.within, "TRIB_WORK_PASSWORD="+h.WorkPassword(p.Name),
		"GIT_ALLOW_PROTOCOL=https:ssh:file", "GIT_TERMINAL_PROMPT=0")
}

// get clones a project, if that hasn't been done.
func (h *Host) get(ctx context.Context, p Project, l *login) error {
	dir := h.clone(p.Name)
	if _, err := os.Stat(filepath.Join(dir, ".git", "HEAD")); err == nil {
		if l == nil {
			return nil
		}
		// It may have come without this connection.
		cmd := exec.CommandContext(ctx, "git", "config", "--replace-all", "credential.helper", l.helper())
		cmd.Dir = dir
		return cmd.Run()
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	// Under another name until it is complete.
	part, err := os.MkdirTemp(filepath.Dir(dir), "."+p.Name+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(part)
	args := []string{"clone", "--quiet", "--no-checkout"}
	if l != nil {
		args = append(args, "--config", "credential.helper="+l.helper())
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "--", p.URL, part)...)
	cmd.Env = h.environment(p, l)
	if said, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("couldn't clone %s: %s", p.URL, firstOf(strings.TrimSpace(string(said)), err.Error()))
	}
	return os.Rename(part, dir)
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
