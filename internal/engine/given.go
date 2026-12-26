package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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

// stepKey is what the answer of a step is about: the files that it sees, the command, and what
// the steps before it gave.
func (t *Trib) stepKey(plan *Config, name, commit string, given map[string]string) (EvidenceKey, error) {
	step := plan.Steps[name]
	in, err := t.input(plannedCheck{name: name, Run: step.Script(), Mise: step.Mise, Files: step.Files}, commit)
	if err != nil {
		return "", err
	}
	return evidenceKey(in.tree, fmt.Sprintf("step\x00%s\x00%q\x00%q", step.Script(), step.Gives, given)), nil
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

// answered looks for the answer that a step gave before, for any stage.
func (t *Trib) answered(plan *Config, name string, now Promotion) (key EvidenceKey, given map[string]string, ok bool, err error) {
	if key, err = t.stepKey(plan, name, now.Commit, givenTo(plan, name, now.Rollout.Given)); err != nil {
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

func (t *Trib) hasAnswer(plan *Config, name string, now Promotion) (ok bool, err error) {
	if plan.Shared(name) {
		_, _, ok, err = t.answered(plan, name, now)
	}
	return ok, err
}

// remember keeps the answer of a step that others need, whatever became of who asked for it.
func (p *promoter) remember(ctx context.Context, s *runningStep) error {
	_, ended, failed := s.state()
	if s.taken || ended == nil {
		return nil
	}
	if s.key != "" && failed == nil {
		var known stepAnswers
		if err := p.repo.readReport(protocol.Given+s.name, &known); err != nil {
			return err
		}
		known.Past = append([]stepAnswer{{s.key, s.given, s.commit, *ended}}, known.Past...)
		data, err := json.Marshal(stepAnswers{known.Past[:min(len(known.Past), keepAnswers)]})
		if err != nil {
			return err
		}
		if err := p.repo.publish(ctx, protocol.Given+s.name, string(data), true); err != nil {
			return err
		}
	}
	s.taken = true
	return nil
}

// making says for which other stage a step that others need runs, if it does.
func (r *runningSteps) making(name, besides string) string {
	for stage, s := range r.by {
		if stage != besides && s.key != "" && s.name == name && !s.taken {
			return stage
		}
	}
	return ""
}
