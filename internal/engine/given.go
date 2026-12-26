package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

// keepAnswers is how many a step has. Going back further than that makes a package again.
const keepAnswers = 1000

// stepAnswer is what a step gave that others need, such as the package it made. The key goes by
// what the step got to see, so that commits with the same files share it.
type stepAnswer struct {
	Key    EvidenceKey       `json:"key"`
	Given  map[string]string `json:"given,omitempty"`
	Commit string            `json:"commit"`
	Time   time.Time         `json:"time"`
}

// stepAnswers are those of one step, newest first.
type stepAnswers struct {
	Past []stepAnswer `json:"past"`
}

// makers runs the steps that others need. Promotions and checks share it, so that no two of
// them make a package at once.
type makers struct {
	backend Backend // without giving way to anything, since a step can't start over; nil outside Watch

	mu     sync.Mutex
	by     map[string]*maker // by step
	failed map[EvidenceKey]*badStep

	keeping sync.Mutex // held while the answers change
}

type maker struct {
	who  string
	done chan struct{}
}

// badStep is one that a check needs and that went wrong. Nobody asked for it, so nobody would
// start it again either.
type badStep struct {
	err   error
	wait  time.Duration
	again time.Time
}

func newMakers() *makers {
	return &makers{by: map[string]*maker{}, failed: map[EvidenceKey]*badStep{}}
}

// begin says that somebody runs a step from now until done is called, or else who does already.
func (m *makers) begin(step, who string) (done func(), other *maker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if other := m.by[step]; other != nil {
		return nil, other
	}
	now := &maker{who, make(chan struct{})}
	m.by[step] = now
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.by, step)
		close(now.done)
	}, nil
}

// fail remembers that a step went wrong, and when it is worth another try.
func (m *makers) fail(key EvidenceKey, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	first, most := recheckAfter, maxRecheck
	if untold(err) != nil {
		first, most = notYetWait, notYetMost
	}
	bad := &badStep{err: err, wait: first}
	if last := m.failed[key]; last != nil {
		bad.wait = max(first, min(last.wait*2, most))
	}
	bad.again = time.Now().Add(bad.wait)
	m.failed[key] = bad
}

func (m *makers) lately(key EvidenceKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bad := m.failed[key]; bad != nil && time.Now().Before(bad.again) {
		return bad.err
	}
	return nil
}

// stepKey is what the answer of a step is about: the files that it sees, the command, and what
// the steps before it gave.
func (t *Reader) stepKey(plan *Config, name, commit string, given map[string]string) (EvidenceKey, error) {
	step := plan.Steps[name]
	in, err := t.input(plannedCheck{name: name, Run: step.Script(), Mise: step.Mise, Files: step.Files}, commit)
	if err != nil {
		return "", err
	}
	return evidenceKey(in.tree, fmt.Sprintf("step\x00%s\x00%q\x00%q", step.Script(), step.Gives, given)), nil
}

// needsKey stands for everything that a check needs, without knowing what the steps give or
// having them run. Evidence is about that too.
func (t *Reader) needsKey(c plannedCheck, commit string) (string, error) {
	keys := map[string]string{}
	for _, name := range c.Plan.InOrder(c.Needs) {
		before := map[string]string{}
		for _, need := range c.Plan.Steps[name].Needs {
			before[need] = keys[need]
		}
		key, err := t.stepKey(c.Plan, name, commit, before)
		if err != nil {
			return "", err
		}
		keys[name] = string(key)
	}
	return fmt.Sprintf("%q", keys), nil
}

// givenTo keeps only what the steps gave that one needs, since its answer is about nothing else.
func givenTo(plan *Config, name string, given map[string]string) map[string]string {
	some := map[string]string{}
	for _, need := range plan.Steps[name].Needs {
		for _, value := range plan.Steps[need].Gives {
			v := cfg.Variable(need, value)
			some[v] = given[v]
		}
	}
	return some
}

// answered looks for the answer that a step gave before, whoever it was for.
func (t *Reader) answered(plan *Config, name, commit string, given map[string]string) (key EvidenceKey, answer map[string]string, ok bool, err error) {
	if key, err = t.stepKey(plan, name, commit, givenTo(plan, name, given)); err != nil {
		return "", nil, false, err
	}
	var known stepAnswers
	if err := t.repo.readReport(protocol.Given+name, &known); err != nil {
		return "", nil, false, err
	}
	i := slices.IndexFunc(known.Past, func(a stepAnswer) bool { return a.Key == key })
	if i < 0 {
		return key, nil, false, nil
	}
	return key, known.Past[i].Given, true, nil
}

// keepAnswer remembers an answer, however often that takes: another package for the next stage
// would be worse than waiting.
func (t *Trib) keepAnswer(ctx context.Context, step string, a stepAnswer) {
	t.makers.keeping.Lock()
	defer t.makers.keeping.Unlock()
	said := false
	for ctx.Err() == nil {
		var known stepAnswers
		err := t.repo.readReport(protocol.Given+step, &known)
		if err == nil {
			known.Past = append([]stepAnswer{a}, known.Past...)
			var data []byte
			if data, err = json.Marshal(stepAnswers{known.Past[:min(len(known.Past), keepAnswers)]}); err == nil {
				err = t.repo.publish(ctx, protocol.Given+step, string(data), true)
			}
		}
		if err == nil {
			return
		}
		if !said {
			fmt.Fprintf(t.out, "couldn't keep what %s gave, trying again: %v\n", step, err)
			said = true
		}
		pause(ctx, notYetWait)
	}
}

// commandWith is the command of a check with what it gets of the steps that it needs.
func (t *Trib) commandWith(ctx context.Context, c plannedCheck, commit string) (string, error) {
	if len(c.Needs) == 0 {
		return c.Script(), nil
	}
	given, err := t.provide(ctx, c, commit)
	return cfg.Check{Run: c.Script(), With: given}.Script(), err
}

// provide returns what a check gets of the steps that it needs, and runs those that nobody
// needed before.
func (t *Trib) provide(ctx context.Context, c plannedCheck, commit string) (cfg.Params, error) {
	given := cfg.Params{}
	for _, name := range c.Plan.InOrder(c.Needs) {
		answer, err := t.need(ctx, c, name, commit, given)
		if err != nil {
			return nil, fmt.Errorf("it needs %s: %w", name, err)
		}
		for value, is := range answer {
			given[cfg.Variable(name, value)] = is
		}
	}
	return given, nil
}

func (t *Trib) need(ctx context.Context, c plannedCheck, name, commit string, given map[string]string) (map[string]string, error) {
	for {
		_, answer, ok, err := t.answered(c.Plan, name, commit, given)
		if err != nil || ok {
			return answer, err
		}
		if t.makers.backend == nil {
			return nil, errors.New("only trib watch runs that, and it hasn't for these files yet")
		}
		done, other := t.makers.begin(name, "the check "+c.name)
		if other == nil {
			return t.makeFor(ctx, c, name, commit, given, done)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-other.done:
		}
	}
}

func (t *Trib) makeFor(ctx context.Context, c plannedCheck, name, commit string, given map[string]string, done func()) (map[string]string, error) {
	defer done()
	// Somebody else may have been done with it just now.
	key, answer, ok, err := t.answered(c.Plan, name, commit, given)
	if err != nil || ok {
		return answer, err
	}
	if err := t.makers.lately(key); err != nil {
		return nil, err
	}
	step := c.Plan.Steps[name]
	limit := step.Longest()
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	answer, err = t.runStep(limited, name, step, commit, []string{"TRIB_COMMIT=" + commit}, givenTo(c.Plan, name, given), func(string) {})
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case limited.Err() != nil && err != nil:
		err = fmt.Errorf("it took more than %s, so trib stopped it", limit)
	}
	if err != nil {
		t.makers.fail(key, err)
		return nil, err
	}
	t.keepAnswer(ctx, name, stepAnswer{key, answer, commit, time.Now().UTC()})
	return answer, ctx.Err()
}

// knownGiven has commands that set what some checks get of the steps they need, as far as
// those ran.
func (t *Trib) knownGiven(config *Config, checks []string, commit string) (lines []string) {
	given := cfg.Params{}
	for _, check := range checks {
		for _, name := range config.InOrder(config.Checks[check].Needs) {
			_, answer, _, err := t.answered(config, name, commit, given)
			if err != nil {
				return nil
			}
			for value, is := range answer {
				given[cfg.Variable(name, value)] = is
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(given)) {
		lines = append(lines, "export "+name+"="+quote(strings.TrimSpace(given[name])))
	}
	return lines
}
