package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Step is something that a project does to the world outside its files, such as starting a
// deployment. A check asks about a commit, so trib may skip it, repeat it or run it from
// nothing. A step has an effect, so trib never runs it again by itself, and says so if it
// can't tell how it ended.
type Step struct {
	Run  string   // a command from the repository, for a worker
	Mise []string // tasks run in order, expanded into Run when decoding
	Use  string   // or else trib-step-<use>, a program that whoever runs the machine installed
	// On is where: worker, or server for the machine that runs trib watch. Commands from the
	// repository can't run there, since it can push and has everybody's tokens.
	On      string
	Files   []string // patterns for the only files that it gets to see
	With    Params
	Secrets []string // names of what only this step gets, from the machine that it runs on
	Gives   []string // names of the values that it leaves for others
	Needs   []string // steps that have to be done before it, once for all stages
	Limit   time.Duration
}

const (
	OnWorker = "worker"
	OnServer = "server"

	// ReleaseKind is what workers take to run steps. No stage can have that name then, or its
	// checks would go to the worker that somebody set apart for releases.
	ReleaseKind = "release"

	// installedParams goes in front of the parameters of an installed program. Whoever can
	// change trib.yaml could otherwise set PATH or LD_PRELOAD for it, and so run anything there.
	installedParams = "TRIB_WITH_"
)

func (s *Step) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		s.On = OnWorker
		return node.Decode(&s.Run)
	}
	commands := 0
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		var err error
		switch key.Value {
		case "run":
			commands++
			err = value.Decode(&s.Run)
		case "mise":
			commands++
			s.Mise, s.Run, err = decodeMise(resolve(value))
		case "use":
			commands++
			err = value.Decode(&s.Use)
		case "on":
			err = value.Decode(&s.On)
		case "files":
			if err = value.Decode(&s.Files); err == nil && len(s.Files) == 0 {
				err = fmt.Errorf("line %d: files is empty; leave it out if the step needs all of them", key.Line)
			}
		case "with":
			err = value.Decode(&s.With)
		case "secrets":
			err = value.Decode(&s.Secrets)
		case "gives":
			err = value.Decode(&s.Gives)
		case "needs":
			err = value.Decode(&s.Needs)
		case "limit":
			if err = value.Decode(&s.Limit); err == nil && s.Limit <= 0 {
				err = fmt.Errorf("line %d: limit is how long the step can take, such as 2h", key.Line)
			}
		default:
			err = fmt.Errorf("line %d: a step has no field %q", key.Line, key.Value)
		}
		if err != nil {
			return err
		}
	}
	if commands > 1 {
		return fmt.Errorf("line %d: specify only one of run, mise and use per step", node.Line)
	}
	if s.On == "" {
		s.On = OnWorker
		if s.Use != "" {
			s.On = OnServer
		}
	}
	return nil
}

func (s Step) validate() error {
	switch {
	case s.Run == "" && s.Use == "":
		return errors.New("needs a command to run, or the name of an installed program to use")
	case s.On != OnWorker && s.On != OnServer:
		return fmt.Errorf("can't run on %q: that has to be worker or server", s.On)
	case s.On == OnServer && s.Use == "":
		return errors.New("can't run a command from the repository on the server, which can push and has every token; install a program there and name it with use")
	case s.Use != "" && !validName.MatchString(s.Use):
		return fmt.Errorf("can't use %q: that must be a name of lowercase letters, digits, - or _", s.Use)
	case s.Use != "" && len(s.Files) > 0:
		return errors.New("can't have files for an installed program")
	}
	for i, name := range s.Secrets {
		if !validVariable.MatchString(name) || slices.Contains(s.Secrets[:i], name) {
			return fmt.Errorf("can't have %q in its secrets: they are names of variables, without values, each once", name)
		}
	}
	for i, name := range s.Gives {
		if !validVariable.MatchString(name) || slices.Contains(s.Gives[:i], name) {
			return fmt.Errorf("can't give %q: gives lists names of values, each once", name)
		}
	}
	return validPatterns(s.Files)
}

// Longest is how long the step can take, with all the times that it said that it isn't done yet.
func (s Step) Longest() time.Duration {
	if s.Limit > 0 {
		return s.Limit
	}
	return 30 * time.Minute
}

// Script is what a worker runs: the command, with its parameters in front.
func (s Step) Script() string {
	if s.Use != "" {
		return Check{Run: "exec " + s.Program(), With: s.Params()}.Script()
	}
	return Check{Run: s.Run, With: s.With}.Script()
}

// Program is what an installed step is called.
func (s Step) Program() string { return "trib-step-" + s.Use }

// Params are the parameters by the name of the variable that each one is.
func (s Step) Params() Params { return s.named(s.With) }

// Given is that for what other steps gave.
func (s Step) Given(values map[string]string) Params { return s.named(values) }

func (s Step) named(values map[string]string) Params {
	if s.Use == "" {
		return values
	}
	named := Params{}
	for name, value := range values {
		named[installedParams+name] = value
	}
	return named
}

// Variable is what others get a value as that a step gives.
func Variable(step, name string) string { return strings.ReplaceAll(step, "-", "_") + "_" + name }

// Shared says whether other steps need a step. Then it runs once for all stages, and its answer
// is kept for as long as what it is about stays the same.
func (c *Config) Shared(name string) bool {
	for _, s := range c.Steps {
		if slices.Contains(s.Needs, name) {
			return true
		}
	}
	for _, check := range c.Checks {
		if slices.Contains(check.Needs, name) {
			return true
		}
	}
	return false
}

// InOrder puts what steps need in front of them, each once.
func (c *Config) InOrder(parts []string) (all []string) {
	var add func(name string)
	add = func(name string) {
		for _, need := range c.Steps[name].Needs {
			if !slices.Contains(all, need) {
				add(need)
			}
		}
		if !c.Shared(name) || !slices.Contains(all, name) {
			all = append(all, name)
		}
	}
	for _, name := range parts {
		add(name)
	}
	return all
}

// circle finds a step that needs itself, through others.
func (c *Config) circle(name string, through []string) error {
	if slices.Contains(through, name) {
		return fmt.Errorf("step %q needs itself: %s", name, strings.Join(append(through, name), " needs "))
	}
	for _, need := range c.Steps[name].Needs {
		if !c.IsStep(need) {
			return fmt.Errorf("step %q needs %q, which isn't a step", name, need)
		}
		if err := c.circle(need, append(slices.Clone(through), name)); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validSteps() error {
	givers := map[string]string{} // by variable
	for _, name := range slices.Sorted(maps.Keys(c.Steps)) {
		step := c.Steps[name]
		if !validName.MatchString(name) {
			return fmt.Errorf("step name %q must be lowercase letters, digits, - or _", name)
		}
		if err := step.validate(); err != nil {
			return fmt.Errorf("step %q %w", name, err)
		}
		if err := c.circle(name, nil); err != nil {
			return err
		}
		for _, value := range step.Gives {
			v := Variable(name, value)
			if other, taken := givers[v]; taken {
				return fmt.Errorf("steps %q and %q both give %s", other, name, v)
			}
			givers[v] = name
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Checks)) {
		for _, need := range c.Checks[name].Needs {
			if !c.IsStep(need) {
				return fmt.Errorf("check %q needs %q, which isn't a step", name, need)
			}
		}
	}
	if len(c.Steps) > 0 && slices.ContainsFunc(c.Stages, func(s Stage) bool { return s.Name == ReleaseKind }) {
		return fmt.Errorf("no stage can be called %s, since that is what workers take to run steps", ReleaseKind)
	}
	return nil
}

// Names is a list that can also be written as its only item.
type Names []string

func (n *Names) UnmarshalYAML(node *yaml.Node) error {
	if resolve(node).Kind == yaml.SequenceNode {
		return node.Decode((*[]string)(n))
	}
	var one string
	if err := node.Decode(&one); err != nil || one == "" {
		return err
	}
	*n = Names{one}
	return nil
}

// Deploys says whether trib can put a commit in the stage's environment.
func (s Stage) Deploys() bool { return len(s.Deploy) > 0 }

// RollsOut says whether that takes steps, or several things in a row. Otherwise it is only an
// adapter.
func (c *Config) RollsOut(s Stage) bool {
	return len(s.Deploy) > 1 || len(s.Deploy) == 1 && c.IsStep(s.Deploy[0])
}

func (c *Config) IsStep(name string) bool {
	_, ok := c.Steps[name]
	return ok
}

// AsksStep says whether a step tells what the stage's environment runs. Otherwise it has an
// address that does.
func (s Stage) AsksStep() bool { return validName.MatchString(s.Environment) }

func (c *Config) validQuestion(s Stage) error {
	name := s.Environment
	step, ok := c.Steps[name]
	switch {
	case !ok:
		return fmt.Errorf("is %q, which is neither a URL nor a step", name)
	case len(step.Needs) > 0:
		return fmt.Errorf("is asked of step %q, which can't need others: it only says what runs there", name)
	case slices.Equal(step.Gives, []string{"commit"}):
		return nil
	}
	known := map[string]bool{}
	for _, part := range c.InOrder(s.Deploy) {
		for _, value := range c.Steps[part].Gives {
			known[Variable(part, value)] = true
		}
	}
	for _, value := range step.Gives {
		if !known[value] {
			return fmt.Errorf("is asked of step %q, which gives %q; that has to be commit, or else what a step that deploys there gives, such as package_version", name, value)
		}
	}
	if len(step.Gives) == 0 {
		return fmt.Errorf("is asked of step %q, which has to give the commit that runs there", name)
	}
	return nil
}
