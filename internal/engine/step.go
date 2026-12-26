package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	cfg "github.com/jonnii/trib/internal/config"
)

// secretPrefix begins the variables that a machine has for steps. A step that names KEY in its
// secrets gets TRIB_SECRET_KEY as KEY, and nothing else gets it.
const secretPrefix = "TRIB_SECRET_"

func secretNames() (names []string) {
	for _, kv := range os.Environ() {
		if name, ok := strings.CutPrefix(kv, secretPrefix); ok {
			name, _, _ = strings.Cut(name, "=")
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// secretEnv is what a step gets of this machine's secrets.
func secretEnv(job Job) (env []string, err error) {
	for _, name := range job.Secrets {
		value := os.Getenv(secretPrefix + name)
		if value == "" {
			return nil, fmt.Errorf("%s needs %s, and this machine has no %s%s", job.Check, name, secretPrefix, name)
		}
		env = append(env, name+"="+value)
	}
	return env, nil
}

// trusted says whether a worker may have a job. An older one would run a step that failed again.
func (o Offer) trusted(job Job) bool {
	return !job.Step || o.Steps && !slices.ContainsFunc(job.Secrets, func(name string) bool { return !slices.Contains(o.Secrets, name) })
}

func wants(job Job) string {
	if len(job.Secrets) == 0 {
		return ""
	}
	return " and has " + strings.Join(job.Secrets, ", ")
}

// mask keeps secrets out of what a step prints. It passes on whole lines, so that a secret
// can't get through in two halves.
type mask struct {
	out     io.Writer
	secrets [][]byte // the longest first, since one can be part of another
	held    []byte
}

func maskFor(job Job, out io.Writer) *mask {
	m := &mask{out: out}
	for _, name := range job.Secrets {
		// A key can have several lines, and a program may print only one of them.
		for line := range strings.Lines(os.Getenv(secretPrefix + name)) {
			if line = strings.TrimSpace(line); len(line) > 3 {
				m.secrets = append(m.secrets, []byte(line))
			}
		}
	}
	slices.SortFunc(m.secrets, func(a, b []byte) int { return len(b) - len(a) })
	return m
}

func (m *mask) Write(p []byte) (int, error) {
	const most = 64 << 10 // of a line
	m.held = append(m.held, p...)
	whole := bytes.LastIndexByte(m.held, '\n') + 1
	if whole == 0 && len(m.held) > most {
		m.hide()
		whole = len(m.held)
		if len(m.secrets) > 0 {
			whole = max(0, whole-len(m.secrets[0]))
		}
	}
	return len(p), m.pass(whole)
}

func (m *mask) flush() error { return m.pass(len(m.held)) }

func (m *mask) hide() {
	for _, secret := range m.secrets {
		m.held = bytes.ReplaceAll(m.held, secret, []byte("***"))
	}
}

func (m *mask) pass(n int) error {
	if n == 0 {
		return nil
	}
	rest := bytes.Clone(m.held[n:])
	m.held = m.held[:n]
	m.hide()
	_, err := m.out.Write(m.held)
	m.held = rest
	return err
}

// stepFailed is what a step that ended badly said last.
type stepFailed struct{ said string }

func (e *stepFailed) Error() string {
	if e.said == "" {
		return "it failed, and printed nothing"
	}
	return "it failed: " + e.said
}

// runStep runs a step once. An error that is Untold says that it isn't done yet, and any other
// that it failed, or that nobody can tell. say hears what it waits for, and nothing once it runs.
func (t *Trib) runStep(ctx context.Context, name string, step cfg.Step, commit string, vars []string, say func(string)) error {
	var output bytes.Buffer
	var said lastWords
	out := io.MultiWriter(&output, &said)
	run := t.stepOnWorker
	if step.On == cfg.OnServer {
		run = t.stepHere
	}
	passed, err := run(ctx, name, step, commit, vars, out, say)
	if err == nil && !passed {
		err = &stepFailed{said.String()}
	}
	fmt.Fprintf(t.out, "  step  %-12s on %s: %s\n", name, short(commit), stepEnd(err))
	if err != nil && output.Len() > 0 {
		fmt.Fprintf(t.out, "%s\n", strings.TrimRight(tail(output.String()), "\n"))
	}
	return err
}

func stepEnd(err error) string {
	switch {
	case err == nil:
		return "done"
	case untold(err) != nil:
		return "not done yet"
	}
	return err.Error()
}

func (t *Trib) stepOnWorker(ctx context.Context, name string, step cfg.Step, commit string, vars []string, out io.Writer, say func(string)) (bool, error) {
	with := cfg.Params{}
	for _, kv := range vars {
		name, value, _ := strings.Cut(kv, "=")
		with[name] = value
	}
	script := cfg.Check{Run: step.Script(), With: with}.Script()
	in, err := t.checkInput(plannedCheck{name: name, Run: script, Mise: step.Mise, Files: step.Files}, commit, true)
	if err != nil {
		return false, err
	}
	job := Job{Check: CheckName(name), Command: script, Commit: in.commit, Kind: cfg.ReleaseKind,
		Rank: 1, Urgent: true, Step: true, Secrets: step.Secrets, Waits: say}
	job.Turn = func(running bool) {
		if running {
			say("")
		}
	}
	res, err := t.backend.Run(ctx, job, out)
	return res.Passed, err
}

// stepHere runs an installed program on this machine. Unlike an adapter it gets only the
// secrets that it names.
func (t *Trib) stepHere(ctx context.Context, name string, step cfg.Step, _ string, vars []string, out io.Writer, _ func(string)) (bool, error) {
	job := Job{Check: CheckName(name), Secrets: step.Secrets}
	secrets, err := secretEnv(job)
	if err != nil {
		return false, err
	}
	hide := maskFor(job, out)
	cmd := (&Local{}).command(ctx, t.repo.Dir, hide, step.Program())
	cmd.Env = append(cmd.Env, vars...)
	for name, value := range step.Params() {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	cmd.Env = append(cmd.Env, secrets...)
	_, err = finish(ctx, cmd)
	hide.flush()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == untoldStatus:
		return false, &Untold{Checks: []string{name}}
	case exit != nil:
		return false, nil
	case errors.Is(err, exec.ErrNotFound):
		return false, fmt.Errorf("%s %w", step.Program(), errNotInstalled)
	}
	return err == nil, err
}
