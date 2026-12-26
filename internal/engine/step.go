package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	cfg "github.com/jonnii/trib/internal/config"
)

// secretPrefix begins the variables that a machine has for steps. A step that names KEY in its
// secrets gets TRIB_SECRET_KEY as KEY, and nothing else gets it.
const secretPrefix = "TRIB_SECRET_"

const (
	// givesVariable has the file where a step leaves values for others.
	givesVariable = "TRIB_GIVES"
	mostGiven     = 16 << 10
)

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

// readGiven reads what a step left in its file, as lines of name=value.
func readGiven(path string, job Job) (map[string]string, error) {
	if len(job.Gives) == 0 {
		return nil, nil
	}
	// The step could have put a link there to something that only trib may read.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, gaveAll(nil, job.Gives)
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, mostGiven+1))
	if err != nil {
		return nil, err
	}
	if len(data) > mostGiven {
		return nil, fmt.Errorf("it left more than %d KB in $%s, which is for short values such as a version", mostGiven>>10, givesVariable)
	}
	given := map[string]string{}
	for line := range strings.Lines(string(data)) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok && slices.Contains(job.Gives, name) {
			given[name] = strings.ToValidUTF8(value, "?")
		}
	}
	for name, value := range given {
		for _, secret := range maskFor(job, nil).secrets {
			if strings.Contains(value, string(secret)) {
				return nil, fmt.Errorf("it gives a secret as %s, and everybody who can read the repository would see that", name)
			}
		}
	}
	return given, gaveAll(given, job.Gives)
}

func gaveAll(given map[string]string, names []string) error {
	for _, name := range names {
		if given[name] == "" {
			return fmt.Errorf("it ended well, but left no %s in $%s", name, givesVariable)
		}
	}
	return nil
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
func (t *Trib) runStep(ctx context.Context, name string, step cfg.Step, commit string, vars []string, given map[string]string, say func(string)) (map[string]string, error) {
	given, output, err := t.tryStep(ctx, name, step, commit, vars, given, false, say)
	fmt.Fprintf(t.out, "  step  %-12s on %s: %s\n", name, short(commit), stepEnd(err))
	if err != nil && output.all.Len() > 0 {
		fmt.Fprintf(t.out, "%s\n", strings.TrimRight(tail(output.all.String()), "\n"))
	}
	return given, err
}

// stepOutput is what a step printed.
type stepOutput struct {
	all  bytes.Buffer
	said lastWords
}

// tryStep is runStep without telling anybody. asks says that it only answers a question.
func (t *Trib) tryStep(ctx context.Context, name string, step cfg.Step, commit string, vars []string, given map[string]string, asks bool, say func(string)) (map[string]string, *stepOutput, error) {
	output := &stepOutput{}
	out := io.MultiWriter(&output.all, &output.said)
	run := t.stepOnWorker
	if step.On == cfg.OnServer {
		run = t.stepHere
	}
	for variable, value := range step.Given(given) {
		vars = append(vars, variable+"="+value)
	}
	res, err := run(ctx, name, step, commit, vars, out, asks, say)
	if err == nil && !res.Passed {
		err = &stepFailed{output.said.String()}
	}
	if err == nil {
		err = gaveAll(res.Given, step.Gives) // an older worker doesn't know that it has to
	}
	return res.Given, output, err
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

func (t *Trib) stepOnWorker(ctx context.Context, name string, step cfg.Step, commit string, vars []string, out io.Writer, asks bool, say func(string)) (Result, error) {
	with := cfg.Params{}
	for _, kv := range vars {
		name, value, _ := strings.Cut(kv, "=")
		with[name] = value
	}
	script := cfg.Check{Run: step.Script(), With: with}.Script()
	in, err := t.checkInput(plannedCheck{name: name, Run: script, Mise: step.Mise, Files: step.Files}, commit, true)
	if err != nil {
		return Result{}, err
	}
	job := Job{Check: CheckName(name), Command: script, Commit: in.commit, Kind: cfg.ReleaseKind,
		Rank: 1, Urgent: true, Step: true, Secrets: step.Secrets, Gives: step.Gives, Asks: asks, Waits: say}
	job.Turn = func(running bool) {
		if running {
			say("")
		}
	}
	if t.makers.backend != nil {
		return t.makers.backend.Run(ctx, job, out)
	}
	return t.backend.Run(ctx, job, out)
}

// stepHere runs an installed program on this machine. Unlike an adapter it gets only the
// secrets that it names.
func (t *Trib) stepHere(ctx context.Context, name string, step cfg.Step, _ string, vars []string, out io.Writer, _ bool, _ func(string)) (res Result, err error) {
	job := Job{Check: CheckName(name), Secrets: step.Secrets, Gives: step.Gives}
	secrets, err := secretEnv(job)
	if err != nil {
		return res, err
	}
	dir, err := os.MkdirTemp("", "trib-step-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(dir)
	gives := filepath.Join(dir, "gives")
	hide := maskFor(job, out)
	cmd := (&Local{}).command(ctx, t.repo.Dir, hide, step.Program())
	cmd.Env = append(cmd.Env, vars...)
	for name, value := range step.Params() {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	cmd.Env = append(append(cmd.Env, secrets...), givesVariable+"="+gives)
	_, err = finish(ctx, cmd)
	hide.flush()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == untoldStatus:
		return res, &Untold{Checks: []string{name}}
	case exit != nil:
		return res, nil
	case errors.Is(err, exec.ErrNotFound):
		return res, fmt.Errorf("%s %w", step.Program(), errNotInstalled)
	}
	if err != nil {
		return res, err
	}
	res.Passed = true
	res.Given, err = readGiven(gives, job)
	return res, err
}
