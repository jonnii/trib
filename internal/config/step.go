package config

import (
	"errors"
	"fmt"
	"slices"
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
	return validPatterns(s.Files)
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
func (s Step) Params() Params {
	if s.Use == "" {
		return s.With
	}
	named := Params{}
	for name, value := range s.With {
		named[installedParams+name] = value
	}
	return named
}

func (c *Config) validSteps() error {
	for name, step := range c.Steps {
		if !validName.MatchString(name) {
			return fmt.Errorf("step name %q must be lowercase letters, digits, - or _", name)
		}
		if err := step.validate(); err != nil {
			return fmt.Errorf("step %q %w", name, err)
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
