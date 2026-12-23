package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const configFile = "trib.yaml"

// Config is a project's trib.yaml. The names of checks and stages are the
// project's own.
type Config struct {
	Checks map[string]Check `yaml:"checks"` // by name
	Stages []Stage          `yaml:"stages"`
	// Adapters connect trib to a project's other tools. Without them it uses only git.
	Adapters struct {
		Stacks string `yaml:"stacks"` // the name in trib-stacks-<name>
		Forge  string `yaml:"forge"`  // the name in trib-forge-<name>
	} `yaml:"adapters"`
	// Approval has patterns for the files that only change with a person's approval.
	Approval []string `yaml:"approval"`
	// Hooks are programs that Watch runs when something happens, by event. Like an
	// adapter's, these are only the names: a hook called x runs trib-hook-x.
	Hooks map[string]string `yaml:"hooks"`
}

// Stage is a tag and the checks a commit must pass before the tag moves to it.
// Every stage but the first only takes commits that passed the one before.
type Stage struct {
	Name   string   `yaml:"name"`
	Checks []string `yaml:"checks"`
	// Environment is set if the checks are about a commit where it runs, rather
	// than about its files. It is a URL that answers with the commit running there.
	Environment string `yaml:"environment"`
	// Deploy is the name in trib-deploy-<name>, the adapter that puts a commit in the
	// environment when somebody promotes it. Without one, trib only says what is ready.
	Deploy string `yaml:"deploy"`
	// Notice has patterns for the files that a person should hear about before they
	// promote a change to them.
	Notice []string `yaml:"notice"`
}

// Tag is the git tag marking the newest commit that passed the stage.
func (s Stage) Tag() string { return "confidence/" + s.Name }

// EnvironmentTag is the git tag marking the commit that the environment runs,
// whether or not it passed.
func (s Stage) EnvironmentTag() string { return "env/" + s.Name }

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
	for name, check := range c.Checks {
		if !validName.MatchString(name) {
			return fmt.Errorf("check name %q must be lowercase letters, digits, - or _", name)
		}
		if err := check.validate(); err != nil {
			return fmt.Errorf("check %q %w", name, err)
		}
	}
	for _, a := range [][2]string{{"stacks", c.Adapters.Stacks}, {"the forge", c.Adapters.Forge}} {
		if a[1] != "" && !validName.MatchString(a[1]) {
			return fmt.Errorf("the adapter for %s must be a name of lowercase letters, digits, - or _, not %q", a[0], a[1])
		}
	}
	if err := validPatterns(c.Approval); err != nil {
		return fmt.Errorf("approval %w", err)
	}
	if len(c.Approval) > 0 && c.Adapters.Forge == "" {
		return errors.New("approval needs an adapter for the forge, which knows who approved what")
	}
	for event, name := range c.Hooks {
		if !slices.Contains(hookEvents, event) {
			return fmt.Errorf("no event called %q for a hook, only %s", event, strings.Join(hookEvents, ", "))
		}
		if !validName.MatchString(name) {
			return fmt.Errorf("the hook for %s must be a name of lowercase letters, digits, - or _, not %q", event, name)
		}
	}
	if len(c.Stages) == 0 {
		return errors.New("no stages defined")
	}
	seen := map[string]bool{}
	for i, s := range c.Stages {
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
		if s.Environment != "" {
			if u, err := url.Parse(s.Environment); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
				return fmt.Errorf("stage %q needs a URL for its environment, not %q", s.Name, s.Environment)
			}
			// Work is checked against the first stage before it lands, when it
			// isn't running anywhere.
			if i == 0 {
				return fmt.Errorf("stage %q is the first, so it can't have an environment", s.Name)
			}
		}
		if s.Environment == "" && (s.Deploy != "" || len(s.Notice) > 0) {
			return fmt.Errorf("stage %q needs an environment before anything can be deployed there", s.Name)
		}
		if s.Deploy != "" && !validName.MatchString(s.Deploy) {
			return fmt.Errorf("the adapter that deploys to %s must be a name of lowercase letters, digits, - or _, not %q", s.Name, s.Deploy)
		}
		if err := validPatterns(s.Notice); err != nil {
			return fmt.Errorf("notice of stage %q %w", s.Name, err)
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
