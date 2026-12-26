package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

const (
	// secretPrefix begins the variables that a machine has for steps. A step that names KEY
	// in its secrets gets TRIB_SECRET_KEY as KEY, and nothing else gets it.
	secretPrefix = "TRIB_SECRET_"
	// givesVariable has the file in which a step leaves values for others, as name=value.
	givesVariable = "TRIB_GIVES"
	// ReleaseKind is what a worker takes to run steps, as in -take release=1.
	ReleaseKind = "release"
	// stepLimit is how long a step gets if it doesn't say.
	stepLimit = 30 * time.Minute
	// notYetWait is how long trib leaves a step alone that said it isn't done yet.
	notYetWait = 15 * time.Second
)

// errStepLost is why a step has no answer although it may have done its work.
var errStepLost = errors.New("nobody can tell how it ended")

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

// trusted says whether a worker has the secrets that a job needs.
func (o Offer) trusted(job Job) bool {
	return !slices.ContainsFunc(job.Secrets, func(name string) bool { return !slices.Contains(o.Secrets, name) })
}

func wants(job Job) string {
	if len(job.Secrets) == 0 {
		return ""
	}
	return " and has " + strings.Join(job.Secrets, ", ")
}

func stepEnv(job Job, given string) (env []string, err error) {
	for _, name := range job.Secrets {
		value, ok := os.LookupEnv(secretPrefix + name)
		if !ok {
			return nil, fmt.Errorf("%s needs %s, and this machine has no %s%s", job.Check, name, secretPrefix, name)
		}
		env = append(env, name+"="+value)
	}
	return append(env, givesVariable+"="+given), nil
}

// readGiven reads what a step left, which has to be all that it says it gives.
func readGiven(file string, names []string) (map[string]string, error) {
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	given := map[string]string{}
	for line := range strings.Lines(string(data)) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok && slices.Contains(names, name) {
			given[name] = value
		}
	}
	for _, name := range names {
		if given[name] == "" {
			return nil, fmt.Errorf("it said it gives %s, and left none in $%s", name, givesVariable)
		}
	}
	return given, nil
}

// hidden takes secrets out of what a step printed.
func hidden(names []string, text []byte) []byte {
	for _, name := range names {
		if value := os.Getenv(secretPrefix + name); len(value) > 3 {
			text = bytes.ReplaceAll(text, []byte(value), []byte("***"))
		}
	}
	return text
}

// givenBefore has what a step gave, by what it was about.
type givenBefore map[EvidenceKey]stepAnswer

type stepAnswer struct {
	Given  map[string]string `json:"given"`
	Commit string            `json:"commit"`
	Time   time.Time         `json:"time"`
}

// stepRun is one go at a list of steps for one commit. The steps come from that commit too, so
// what puts it in production is what put it in staging.
type stepRun struct {
	*Trib
	config *Config
	commit string
	say    func(string)
}

var needsTurn sync.Mutex // so that two stages don't make the same package twice

// need runs what a step needs, or takes the answers from when that ran before. Such a step
// doesn't hear what it is for, since the answer goes for every stage.
func (r stepRun) need(ctx context.Context, name string) (vars map[string]string, err error) {
	vars = map[string]string{}
	for _, n := range r.config.Steps[name].Needs {
		given, err := r.once(ctx, n)
		if err != nil {
			return nil, err
		}
		maps.Copy(vars, given)
	}
	return vars, nil
}

func (r stepRun) once(ctx context.Context, name string) (map[string]string, error) {
	step := r.config.Steps[name]
	vars, err := r.need(ctx, name)
	if err != nil {
		return nil, err
	}
	in, err := r.input(plannedCheck{name: name, Run: step.Script(), Files: step.Files}, r.commit)
	if err != nil {
		return nil, err
	}
	key := evidenceKey(in.tree, fmt.Sprintf("step\x00%s\x00%q\x00%v", step.Script(), step.Gives, vars))
	needsTurn.Lock()
	defer needsTurn.Unlock()
	known := givenBefore{}
	if err := r.repo.readReport(protocol.Given+name, &known); err != nil {
		return nil, err
	}
	if k, ok := known[key]; ok {
		fmt.Fprintf(r.out, "  step  %-12s has an answer from %s\n", name, short(k.Commit))
		return named(name, k.Given), nil
	}
	given, err := r.do(ctx, name, vars, nil)
	if err != nil {
		return nil, err
	}
	known[key] = stepAnswer{given, r.commit, time.Now().UTC()}
	data, err := json.Marshal(known)
	if err != nil {
		return nil, err
	}
	return named(name, given), r.repo.publish(ctx, protocol.Given+name, string(data), !r.local)
}

func named(step string, given map[string]string) map[string]string {
	vars := map[string]string{}
	for name, value := range given {
		vars[cfg.Variable(step, name)] = value
	}
	return vars
}

// do runs a step until it has an answer. One that says it isn't done yet is asked again.
func (r stepRun) do(ctx context.Context, name string, vars, about map[string]string) (map[string]string, error) {
	step := r.config.Steps[name]
	limit := cmp.Or(step.Limit, stepLimit)
	ctx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("%s took more than %s", name, limit))
	defer cancel()
	all := map[string]string{"TRIB_COMMIT": r.commit}
	maps.Copy(all, vars)
	maps.Copy(all, about)
	r.say(name + " is running")
	for {
		fmt.Fprintf(r.out, "  step  %-12s on %s, %s\n", name, short(r.commit), step.On)
		given, said, err := r.try(ctx, name, step, all)
		switch late := untold(err); {
		case err == nil:
			return given, nil
		case ctx.Err() != nil:
			return nil, context.Cause(ctx)
		case late == nil:
			if said != "" {
				err = fmt.Errorf("%w: %s", err, said)
			}
			return nil, fmt.Errorf("%s: %w", name, err)
		default:
			r.say(name + " isn't done yet: " + cmp.Or(late.Said, "it didn't say why"))
		}
		pause(ctx, notYetWait)
	}
}

func (r stepRun) try(ctx context.Context, name string, step cfg.Step, vars map[string]string) (given map[string]string, said string, err error) {
	var output bytes.Buffer
	var words lastWords
	defer func() { said = words.String() }()
	if step.On == cfg.OnServer {
		given, err = r.here(ctx, name, step, vars, io.MultiWriter(&output, &words))
		return given, "", err
	}
	script := cfg.Check{Run: step.Script(), With: vars}.Script()
	in, err := r.checkInput(plannedCheck{name: name, Run: script, Files: step.Files}, r.commit, true)
	if err != nil {
		return nil, "", err
	}
	job := Job{Rank: 1, Urgent: true, Check: CheckName(name), Command: script,
		Commit: in.commit, Kind: ReleaseKind, Step: true, Secrets: step.Secrets, Gives: step.Gives}
	res, err := r.backend.Run(ctx, job, io.MultiWriter(&output, &words))
	if err == nil && !res.Passed {
		err = errors.New("failed")
	}
	return res.Given, "", err
}

// here runs an installed program on this machine. It gets what adapters get.
func (r stepRun) here(ctx context.Context, name string, step cfg.Step, vars map[string]string, out io.Writer) (map[string]string, error) {
	dir, err := os.MkdirTemp("", "trib-step-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	given := filepath.Join(dir, "gives")
	job := Job{Check: CheckName(name), Secrets: step.Secrets}
	env, err := stepEnv(job, given)
	if err != nil {
		return nil, err
	}
	for _, set := range []map[string]string{step.With, vars} {
		for name, value := range set {
			env = append(env, name+"="+value)
		}
	}
	cmd := (&Local{}).command(ctx, r.repo.Dir, out, "trib-step-"+step.Use)
	cmd.Env = slices.Concat(cmd.Env, adapterEnv(), env)
	_, err = finish(ctx, cmd)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == untoldStatus:
		return nil, &Untold{Checks: []string{name}}
	case exit != nil:
		return nil, errors.New("failed")
	case err != nil:
		return nil, err
	}
	return readGiven(given, step.Gives)
}

// runningByStep has a step say what an environment runs.
func (t *Trib) runningByStep(ctx context.Context, ref string, stage Stage) (string, error) {
	head, err := t.repo.commit(ref)
	if err != nil {
		return "", err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return "", err
	}
	r := stepRun{Trib: t, config: config, commit: head, say: func(string) {}}
	given, said, err := r.try(ctx, stage.Environment, config.Steps[stage.Environment], map[string]string{"TRIB_STAGE": stage.Name})
	if err != nil {
		return "", fmt.Errorf("asking what %s is running: %s: %w %s", stage.Name, stage.Environment, err, said)
	}
	if given["commit"] == "" {
		return t.commitWith(stage, given)
	}
	if !commitID.MatchString(given["commit"]) {
		return "", fmt.Errorf("asking what %s is running: %s gives %q for commit, which isn't a full hash", stage.Name, stage.Environment, given["commit"])
	}
	return given["commit"], nil
}

// commitWith finds what was promoted with a package that an environment says it runs. Several
// commits can share one, so only what was promoted last can say which of them it is.
func (t *Trib) commitWith(stage Stage, given map[string]string) (string, error) {
	rep, err := t.repo.promotions(stage.Name)
	if err != nil {
		return "", err
	}
	for _, p := range rep.Past {
		has := len(given) > 0 && p.State != PromotionStateRefused
		for name, value := range given {
			has = has && p.Given[name] == value
		}
		if has {
			return p.Commit, nil
		}
	}
	return "", fmt.Errorf("%s runs %v, which trib didn't put there", stage.Name, given)
}

// releases are those under way in this process.
type releases struct {
	by map[string]*release
	wg sync.WaitGroup
}

type release struct {
	mu    sync.Mutex
	why   string
	url   string
	given map[string]string
	ended time.Time // when its steps were done
	err   error
}

func (r *release) say(why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.why = why
}

func (r *release) take(vars map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.given = maps.Clone(r.given)
	if r.given == nil {
		r.given = map[string]string{}
	}
	maps.Copy(r.given, vars)
	for name, value := range vars {
		if strings.HasSuffix(name, "_url") {
			r.url = value
		}
	}
}

// advanceRelease starts the steps that put a commit somewhere, or says how they are doing.
func (p *promoter) advanceRelease(ctx context.Context, ref string, stage Stage, rep PromotionReport, now Promotion) error {
	was := now
	r := p.release.by[now.ID]
	at := time.Now().UTC()
	switch {
	case r == nil && now.Started:
		// Steps have effects, so they never run again without somebody's decision.
		now.end(PromotionStateFailed, "trib watch was replaced during "+cmp.Or(now.Why, "it")+", so nobody can tell how it ended; look there before you promote again", at)
	case r == nil:
		now.Started = true
		r = &release{why: "about to start"}
		if p.release.by == nil {
			p.release.by = map[string]*release{}
		}
		p.release.by[now.ID] = r
		now.Why = r.why
		if err := p.keep(ctx, stage, rep, now); err != nil { // before anything starts
			delete(p.release.by, now.ID)
			return err
		}
		p.release.wg.Go(func() {
			err := p.runRelease(ctx, stage, now, r)
			r.mu.Lock()
			defer r.mu.Unlock()
			r.err, r.ended = err, time.Now()
		})
		return nil
	default:
		r.mu.Lock()
		now.Why, now.URL, now.Given = r.why, r.url, r.given
		ended, err := r.ended, r.err
		r.mu.Unlock()
		switch {
		case ended.IsZero():
		case err != nil && ctx.Err() != nil:
			return nil // the next one says that it was cut off
		case err != nil:
			now.end(PromotionStateFailed, err.Error(), at)
		default:
			runs, err := p.running(ctx, ref, stage)
			switch {
			case err != nil:
				now.Why = err.Error()
			case runs != now.Commit:
				now.Why = fmt.Sprintf("%s is done, but the environment says that it runs %s", stage.Deploy, short(runs))
			default:
				now.end(PromotionStateDone, "", at)
			}
			if now.Ended == nil && time.Since(ended) > silentLimit {
				now.end(PromotionStateFailed, now.Why, at)
			}
		}
	}
	if reflect.DeepEqual(was, now) {
		return nil
	}
	return p.keep(ctx, stage, rep, now)
}

func (p *promoter) keep(ctx context.Context, stage Stage, rep PromotionReport, now Promotion) error {
	i := slices.IndexFunc(rep.Past, func(o Promotion) bool { return o.ID == now.ID })
	if rep.Past[i].State != now.State || rep.Past[i].Why != now.Why {
		fmt.Fprintf(p.out, "%s: %s\n", stage.Name, now)
	}
	rep.Past[i] = now
	return p.report(ctx, stage, rep)
}

func (p *promoter) runRelease(ctx context.Context, stage Stage, now Promotion, state *release) error {
	config, err := p.repo.config(now.Commit)
	if err != nil {
		return err
	}
	r := stepRun{Trib: p.Trib, config: config, commit: now.Commit, say: state.say}
	names := stage.Release
	if then, err := config.Stage(stage.Name); err == nil && len(then.Release) > 0 {
		names = then.Release
	}
	about := map[string]string{"TRIB_STAGE": stage.Name, "TRIB_FROM": now.From, "TRIB_PROMOTION": now.ID}
	vars := map[string]string{}
	for _, name := range names {
		if _, ok := config.Steps[name]; !ok {
			if err := r.adapter(ctx, name, stage, now); err != nil {
				return err
			}
			continue
		}
		needs, err := r.need(ctx, name)
		if err != nil {
			return err
		}
		state.take(needs)
		maps.Copy(vars, needs)
		given, err := r.do(ctx, name, vars, about)
		if err != nil {
			return err
		}
		state.take(named(name, given))
		maps.Copy(vars, named(name, given))
	}
	return nil
}

// adapter has one deploy as part of a release, between a project's own steps.
func (r stepRun) adapter(ctx context.Context, name string, stage Stage, now Promotion) error {
	ctx, cancel := context.WithTimeoutCause(ctx, deployLimit, fmt.Errorf("%s took more than %s", name, deployLimit))
	defer cancel()
	began := time.Now().UTC()
	for {
		var answer adapter.DeployAnswer
		err := r.repo.askAdapter(ctx, "trib-deploy-"+name, adapter.DeployRequest{Version: adapter.Version, Ask: "deploy",
			Stage: stage.Name, Commit: now.Commit, Since: began}, &answer)
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx)
		case err != nil && time.Since(began) > silentLimit:
			return err
		case err != nil:
			r.say(err.Error())
		case answer.State == adapter.Failed:
			return fmt.Errorf("%s: %s", name, answer.Why)
		case answer.State == adapter.Deployed:
			return nil
		default:
			r.say(name + ": " + answer.Why)
		}
		pause(ctx, 5*time.Second)
	}
}

// askStep has a step decide about a promotion: it says yes by ending well, and that it can't
// tell yet with the exit status for that. Its last words are the reason.
func (p *promoter) askStep(ctx context.Context, config *Config, req adapter.PromotionRequest, name string, a *adapter.PromotionAnswer) error {
	r := stepRun{Trib: p.Trib, config: config, commit: req.Commit, say: func(string) {}}
	vars, err := r.need(ctx, name)
	if err != nil {
		return err
	}
	vars["TRIB_COMMIT"], vars["TRIB_STAGE"], vars["TRIB_FROM"] = req.Commit, req.Stage, req.From
	_, said, err := r.try(ctx, name, config.Steps[name], vars)
	passed := err == nil
	switch late := untold(err); {
	case late != nil:
		a.Pending, a.Reason = true, cmp.Or(late.Said, said)
	case passed || err.Error() == "failed":
		a.Passed, a.Reason = &passed, said
	default:
		return err
	}
	return nil
}
