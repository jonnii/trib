package main

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"

	"go.yaml.in/yaml/v3"
)

const configFile = "trib.yaml"

// Config is a project's trib.yaml. The names of checks and stages are the
// project's own.
type Config struct {
	Checks map[string]string `yaml:"checks"` // name to shell command
	Stages []Stage           `yaml:"stages"`
}

// Stage is a tag and the checks a commit must pass before the tag moves to it.
type Stage struct {
	Name   string   `yaml:"name"`
	Checks []string `yaml:"checks"`
}

// Tag is the git tag marking the newest commit that passed the stage.
func (s Stage) Tag() string { return "confidence/" + s.Name }

// Names end up in tags and commit trailers, so they can't hold spaces.
var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

func parseConfig(data []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", configFile, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", configFile, err)
	}
	return &c, nil
}

func (c *Config) validate() error {
	for name, command := range c.Checks {
		if !validName.MatchString(name) {
			return fmt.Errorf("check name %q must be lowercase letters, digits, - or _", name)
		}
		if command == "" {
			return fmt.Errorf("check %q has no command", name)
		}
	}
	if len(c.Stages) == 0 {
		return errors.New("no stages defined")
	}
	seen := map[string]bool{}
	for _, s := range c.Stages {
		if !validName.MatchString(s.Name) {
			return fmt.Errorf("stage name %q must be lowercase letters, digits, - or _", s.Name)
		}
		if seen[s.Name] {
			return fmt.Errorf("stage %q is defined twice", s.Name)
		}
		seen[s.Name] = true
		// A stage with no checks would pass everything.
		if len(s.Checks) == 0 {
			return fmt.Errorf("stage %q has no checks", s.Name)
		}
		for _, name := range s.Checks {
			if _, ok := c.Checks[name]; !ok {
				return fmt.Errorf("stage %q uses unknown check %q", s.Name, name)
			}
		}
	}
	return nil
}

// stage finds a stage by name. An empty name means the first one.
func (c *Config) stage(name string) (Stage, error) {
	if name == "" {
		return c.Stages[0], nil
	}
	for _, s := range c.Stages {
		if s.Name == name {
			return s, nil
		}
	}
	return Stage{}, fmt.Errorf("no stage named %q in %s", name, configFile)
}
