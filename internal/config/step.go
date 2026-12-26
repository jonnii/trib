package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Step is something that a project does to the world outside its files, such as making a
// package or starting a deployment. A check asks about a commit, so trib may skip it, repeat it
// or run it from nothing. A step has an effect, so trib runs it when it has to and says so if it
// can't tell how it ended.
type Step struct {
	Run  string   // a command from the repository, for a worker
	Mise []string // tasks run in order, expanded into Run when decoding
	Use  string   // or else trib-step-<use>, a program that whoever runs the machine installed
	// On is where: worker, or server for the machine that runs trib watch. Commands from the
	// repository can't run there, since it can push and has everybody's tokens.
	On      string
	Files   []string // what it gets to see, and what a kept answer is about
	With    Params
	Secrets []string // names of what only this step gets, from the machine that it runs on
	Needs   []string // steps whose answers it gets
	Gives   []string // names of the values that it leaves for others
	Limit   time.Duration
}

const (
	OnWorker = "worker"
	OnServer = "server"
)

func (s *Step) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		s.On = OnWorker
		return node.Decode(&s.Run)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		var err error
		switch key.Value {
		case "run":
			err = value.Decode(&s.Run)
		case "mise":
			s.Mise, s.Run, err = decodeMise(resolve(value))
		case "use":
			err = value.Decode(&s.Use)
		case "on":
			err = value.Decode(&s.On)
		case "files":
			err = value.Decode(&s.Files)
		case "with":
			err = value.Decode(&s.With)
		case "secrets":
			err = value.Decode(&s.Secrets)
		case "needs":
			err = value.Decode(&s.Needs)
		case "gives":
			err = value.Decode(&s.Gives)
		case "limit":
			err = value.Decode(&s.Limit)
		default:
			err = fmt.Errorf("line %d: a step has no field %q", key.Line, key.Value)
		}
		if err != nil {
			return err
		}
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
	case (s.Run == "") == (s.Use == ""):
		return errors.New("needs either a command to run, or the name of an installed program to use")
	case s.On != OnWorker && s.On != OnServer:
		return fmt.Errorf("runs on %q, but that has to be worker or server", s.On)
	case s.On == OnServer && s.Use == "":
		return errors.New("can't run a command from the repository on the server, which can push and has every token; install a program there and name it with use")
	case s.Use != "" && !validName.MatchString(s.Use):
		return fmt.Errorf("can't use %q, which isn't a name", s.Use)
	case s.Limit < 0:
		return errors.New("has a limit below zero")
	}
	for _, name := range slices.Concat(s.Secrets, s.Gives) {
		if !validVariable.MatchString(name) {
			return fmt.Errorf("can't have %q in secrets or gives: they are names of variables", name)
		}
	}
	return validPatterns(s.Files)
}

// Script is what a worker runs: the command, with its parameters in front.
func (s Step) Script() string {
	if s.Use != "" {
		return Check{Run: "exec trib-step-" + s.Use, With: s.With}.Script()
	}
	return Check{Run: s.Run, With: s.With}.Script()
}

// Variable is what a value that a step gives is called for others.
func Variable(step, name string) string { return strings.ReplaceAll(step, "-", "_") + "_" + name }

func (c *Config) validSteps() error {
	for name, step := range c.Steps {
		if !validName.MatchString(name) {
			return fmt.Errorf("step name %q must be lowercase letters, digits, - or _", name)
		}
		if err := step.validate(); err != nil {
			return fmt.Errorf("step %q %w", name, err)
		}
		if err := c.leads(name, nil); err != nil {
			return err
		}
	}
	return nil
}

// leads says whether what a step needs exists and doesn't need the step itself.
func (c *Config) leads(name string, through []string) error {
	if slices.Contains(through, name) {
		return fmt.Errorf("step %q needs itself: %s", name, strings.Join(append(through, name), " needs "))
	}
	for _, need := range c.Steps[name].Needs {
		if _, ok := c.Steps[need]; !ok {
			return fmt.Errorf("step %q needs %q, which isn't a step", name, need)
		}
		if err := c.leads(need, append(slices.Clone(through), name)); err != nil {
			return err
		}
	}
	return nil
}

// names is a list that can also be written as its only item.
type names []string

func (n *names) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.SequenceNode {
		return node.Decode((*[]string)(n))
	}
	var one string
	if err := node.Decode(&one); err != nil {
		return err
	}
	*n = names{one}
	return nil
}
