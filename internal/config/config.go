package config

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const File = "trib.yaml"

// Config is a project's trib.yaml. The names of checks and stages are the
// project's own.
type Config struct {
	Checks map[string]Check `yaml:"checks"` // by name
	Stages []Stage          `yaml:"stages"`
	// Steps are what a project does to the world, by name. A stage's deploy can name them.
	Steps map[string]Step `yaml:"steps"`
	// Ignore has patterns for the files that never need a build. No check gets them, unless
	// it declares its files itself, and an environment needn't run a commit that changes
	// nothing else.
	Ignore []string `yaml:"ignore"`
	// Adapters connect trib to a project's other tools. Without them it uses only git.
	Adapters struct {
		Stacks string `yaml:"stacks"` // the name in trib-stacks-<name>
		Forge  string `yaml:"forge"`  // the name in trib-forge-<name>
		Merge  string `yaml:"merge"`  // the name in trib-merge-<name>
	} `yaml:"adapters"`
	// Evidence says whose evidence counts. Without it, that is what trib itself landed.
	Evidence string `yaml:"evidence"`
	// Approval has patterns for the files that only change with a person's approval.
	Approval []string `yaml:"approval"`
	// Cleanup is how long after work landed trib deletes its branch, or "never".
	Cleanup string `yaml:"cleanup"`
	// Dials have the ends of normal ranges that a team chose itself, see engine.Dial.
	Dials struct {
		TimeToLand time.Duration `yaml:"time-to-land"`
	} `yaml:"dials"`
	// Hooks are programs that Watch runs when something happens, by event. Like an
	// adapter's, these are only the names: a hook called x runs trib-hook-x.
	Hooks map[string]string `yaml:"hooks"`
	// Optional names settings that a version of trib may go on without if it doesn't know
	// them, see settings.go. It refuses the file for any others.
	Optional []string `yaml:"optional"`
	// Skipped has the ones that this version goes without.
	Skipped []string `yaml:"-"`
}

// Stage is a tag and the checks a commit must pass before the tag moves to it.
// Every stage but the first only takes commits that passed the one before.
type Stage struct {
	Name string `yaml:"name"`
	// Uses are the checks and what each one gets here, and Checks has only their names.
	Uses   []Use    `yaml:"checks"`
	Checks []string `yaml:"-"`
	// Environment is set if the checks are about a commit where it runs, rather
	// than about its files. It is a URL that answers with the commit running there, or a step
	// that gives it, or the package that a commit was deployed with.
	Environment string `yaml:"environment"`
	// Deploy is what puts a commit in the environment when somebody promotes it, in order:
	// steps, or names in trib-deploy-<name> for adapters. Without any, trib only says what is
	// ready.
	Deploy Names `yaml:"deploy"`
	// Promotion names hooks for this destination, separate from the checks run there.
	Promotion *PromotionHooks `yaml:"promotion"`
	// Notice has patterns for the files that a person should hear about before they
	// promote a change to them.
	Notice []string `yaml:"notice"`
	// Lands says that the environment runs the trib that lands this repository's work. A
	// commit only passes once it has landed some there.
	Lands bool `yaml:"lands"`
	// Hotfix says what a hotfix for the environment needs. Without it, that is every check
	// of the stages before this one that isn't about an environment.
	Hotfix *HotfixRules `yaml:"hotfix"`
}

// PromotionHooks ask steps, or trib-hook-<name>, about an exact change to an environment.
type PromotionHooks struct {
	Required []string `yaml:"required"`
	Advisory []string `yaml:"advisory"`
}

func (h PromotionHooks) validate(stage Stage) error {
	if stage.Environment == "" {
		return fmt.Errorf("stage %q needs an environment for promotion hooks", stage.Name)
	}
	seen := map[string]bool{}
	for _, name := range slices.Concat(h.Required, h.Advisory) {
		if !validName.MatchString(name) || seen[name] {
			return fmt.Errorf("invalid or duplicate promotion hook %q for %s", name, stage.Name)
		}
		seen[name] = true
	}
	if len(seen) == 0 {
		return fmt.Errorf("promotion for %s needs required or advisory hooks", stage.Name)
	}
	return nil
}

// EvidenceOfAnyone is what Evidence is if it counts whoever brought it to the branch.
const EvidenceOfAnyone = "anyone"

// Tag is the git tag marking the newest commit that passed the stage.
func (s Stage) Tag() string { return "confidence/" + s.Name }

// EnvironmentTag is the git tag marking the commit that the environment runs,
// whether or not it passed.
func (s Stage) EnvironmentTag() string { return "env/" + s.Name }

// Names end up in tags and commit trailers, so they can't hold spaces.
var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidName says whether something can be the name of an adapter.
func ValidName(name string) bool { return validName.MatchString(name) }

// Parse decodes and validates a trib.yaml file.
func Parse(data []byte) (*Config, error) {
	var c Config
	var file yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	skipped, err := skipUnknown(&file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	if err := file.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	c.Skipped = skipped
	for i, s := range c.Stages {
		for _, use := range s.Uses {
			c.Stages[i].Checks = append(c.Stages[i].Checks, use.Name)
		}
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	c.ignore()
	return &c, nil
}

// ignore gives the checks of files that don't declare any all but the ignored ones.
func (c *Config) ignore() {
	for _, s := range c.Stages {
		names := s.Checks
		if s.Environment != "" { // what runs there isn't chosen by files
			names = nil
			for _, use := range c.hotfixUses(s) {
				names = append(names, use.Name)
			}
		}
		for _, name := range names {
			if check := c.Checks[name]; len(check.Files) == 0 {
				check.Files = c.Needed()
				c.Checks[name] = check
			}
		}
	}
}

// Needed has patterns for all files that aren't ignored, or none if no file is.
func (c *Config) Needed() (patterns []string) {
	for _, p := range c.Ignore {
		patterns = append(patterns, "!"+p)
	}
	return patterns
}

func (c *Config) validate() error {
	if c.Evidence != "" && c.Evidence != EvidenceOfAnyone {
		return fmt.Errorf("evidence can only be %s, not %q; without it, only the evidence of what trib landed counts", EvidenceOfAnyone, c.Evidence)
	}
	for name, check := range c.Checks {
		if !validName.MatchString(name) {
			return fmt.Errorf("check name %q must be lowercase letters, digits, - or _", name)
		}
		if err := check.validate(); err != nil {
			return fmt.Errorf("check %q %w", name, err)
		}
	}
	for _, a := range [][2]string{{"stacks", c.Adapters.Stacks}, {"the forge", c.Adapters.Forge}, {"merging", c.Adapters.Merge}} {
		if a[1] != "" && !validName.MatchString(a[1]) {
			return fmt.Errorf("the adapter for %s must be a name of lowercase letters, digits, - or _, not %q", a[0], a[1])
		}
	}
	if c.Dials.TimeToLand < 0 {
		return fmt.Errorf("dials: time-to-land must be how long landing normally takes at most, such as 10m, not %v", c.Dials.TimeToLand)
	}
	if err := validPatterns(c.Ignore); err != nil {
		return fmt.Errorf("ignore %w", err)
	}
	for _, p := range c.Ignore {
		if strings.HasPrefix(p, "!") {
			return fmt.Errorf("ignore can't have %q: it lists what to ignore, and nothing to keep", p)
		}
	}
	if err := validPatterns(c.Approval); err != nil {
		return fmt.Errorf("approval %w", err)
	}
	if len(c.Approval) > 0 && c.Adapters.Forge == "" {
		return errors.New("approval needs an adapter for the forge, which knows who approved what")
	}
	if _, _, err := parseCleanup(c.Cleanup); err != nil {
		return err
	}
	for event, name := range c.Hooks {
		if !validName.MatchString(name) {
			return fmt.Errorf("the hook for %s must be a name of lowercase letters, digits, - or _, not %q", event, name)
		}
		if c.IsStep(name) && event == RiskHook {
			return fmt.Errorf("the hook for %s has to be a program that you install, and not the step %q", event, name)
		}
		if len(c.Steps[name].Needs) > 0 {
			return fmt.Errorf("step %q is a hook for %s, so it can't need other steps", name, event)
		}
	}
	if len(c.Stages) == 0 {
		return errors.New("no stages defined")
	}
	if err := c.validSteps(); err != nil {
		return err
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
			if s.AsksStep() {
				if err := c.validQuestion(s); err != nil {
					return fmt.Errorf("the environment of stage %q %w", s.Name, err)
				}
			} else if u, err := url.Parse(s.Environment); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
				return fmt.Errorf("stage %q needs a URL for its environment, not %q", s.Name, s.Environment)
			}
			// Work is checked against the first stage before it lands, when it
			// isn't running anywhere.
			if i == 0 {
				return fmt.Errorf("stage %q is the first, so it can't have an environment", s.Name)
			}
		}
		if s.Environment == "" && (s.Deploys() || len(s.Notice) > 0) {
			return fmt.Errorf("stage %q needs an environment before anything can be deployed there", s.Name)
		}
		if s.Environment == "" && s.Lands {
			return fmt.Errorf("stage %q needs an environment that runs trib before that can land work", s.Name)
		}
		for _, name := range s.Deploy {
			if !validName.MatchString(name) {
				return fmt.Errorf("what deploys to %s must be a name of lowercase letters, digits, - or _, not %q", s.Name, name)
			}
		}
		if s.Promotion != nil {
			if err := s.Promotion.validate(s); err != nil {
				return err
			}
			for _, name := range slices.Concat(s.Promotion.Required, s.Promotion.Advisory) {
				if len(c.Steps[name].Needs) > 0 {
					return fmt.Errorf("step %q decides about promotions to %s, before any other step runs, so it can't need one", name, s.Name)
				}
			}
		}
		if err := validPatterns(s.Notice); err != nil {
			return fmt.Errorf("notice of stage %q %w", s.Name, err)
		}
		if err := c.validUses(s.Uses); err != nil {
			return fmt.Errorf("stage %q %w", s.Name, err)
		}
		for _, name := range s.Checks {
			if i == 0 && len(c.Checks[name].Needs) > 0 {
				return fmt.Errorf("stage %q can't use check %q, which needs a step: that only runs for what landed, so use it in a later stage", s.Name, name)
			}
		}
	}
	for i, s := range c.Stages {
		if s.Hotfix != nil {
			if err := c.validHotfix(i); err != nil {
				return fmt.Errorf("hotfix of stage %q %w", s.Name, err)
			}
		}
	}
	return nil
}

// DefaultCleanup is how long branches stay after they landed if trib.yaml doesn't say.
const DefaultCleanup = time.Hour

// CleanupAfter says how long after work landed its branch goes, and whether it does at all.
func (c *Config) CleanupAfter() (after time.Duration, on bool) {
	after, on, err := parseCleanup(c.Cleanup)
	return after, on && err == nil
}

func parseCleanup(text string) (after time.Duration, on bool, err error) {
	switch text {
	case "":
		return DefaultCleanup, true, nil
	case "never", "off", "false", "no":
		return 0, false, nil
	}
	if days, ok := strings.CutSuffix(text, "d"); ok {
		n, err := strconv.Atoi(days)
		if err == nil && n > 0 && n <= 3650 {
			return time.Duration(n) * 24 * time.Hour, true, nil
		}
	} else if after, err := time.ParseDuration(text); err == nil && after > 0 {
		return after, true, nil
	}
	return 0, false, fmt.Errorf("cleanup must be how long branches stay after they landed, such as 1h or 7d, or never, not %q", text)
}

// Stage finds a stage by name. An empty name means the first one.
func (c *Config) Stage(name string) (Stage, error) {
	if name == "" {
		return c.Stages[0], nil
	}
	for _, s := range c.Stages {
		if s.Name == name {
			return s, nil
		}
	}
	return Stage{}, fmt.Errorf("no stage named %q in %s", name, File)
}

// HookEvents are what a hook can be for:
//
//	broken       a stage's checks started to fail
//	blamed       it is known which commit is to blame for that
//	mended       they pass again
//	stopped      nothing lands, because checks fail on a commit that passed before
//	started      that is over
//	taken-out    trib took a commit out, and somebody has to mend it
//	handed-back  work can't land as it is
//	flaky        a check failed and then passed on the same files
//	disproved    a check passed, but fails from nothing on the same commit
var HookEvents = []string{"broken", "blamed", "mended", "stopped", "started", "taken-out", "handed-back", "flaky", "disproved"}

// RiskHook is the hook that isn't told of anything, but asked how risky work is.
const RiskHook = "risk"

// Check is a shell command and the files that its answer depends on. In trib.yaml it
// is only the command if it doesn't declare any.
type Check struct {
	Run  string
	Mise []string // tasks run in order, expanded into Run when decoding
	// Files are patterns for the only files that the command gets to see, so that a
	// pass can't depend on any others. Without them it sees all.
	Files []string
	// Env names the only variables that the command gets, besides the usual ones. An
	// empty list means none, and without a list it gets all.
	Env []string
	// Needs are steps that have to be done before it, such as one that makes a package. The
	// check gets what they give. Plan is where they are, see Used.
	Needs []string
	Plan  *Config `yaml:"-"`
	// Limit is how long it can run before that counts as a failure. Without it, trib watch
	// goes by how long the check usually takes.
	Limit time.Duration
	// With has the parameters of the command, which are variables for it, by name. Where the
	// check is used can set others for that.
	With Params
	// Anywhere says that a pass counts whatever kind of machine it was on. Without it, that
	// has to be one like those that decide what lands.
	Anywhere bool
	// Tests is a pattern for the reports that the command writes about its tests, in the
	// format of JUnit. They only say more about the answer, so evidence doesn't depend on it.
	Tests string
}

func (c *Check) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return node.Decode(&c.Run)
	}
	var hasCommand bool
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		var err error
		switch key.Value {
		case "run", "mise":
			if hasCommand {
				return fmt.Errorf("line %d: specify only one command per check (run or mise)", key.Line)
			}
			hasCommand = true
			if key.Value == "run" {
				err = value.Decode(&c.Run)
			} else {
				c.Mise, c.Run, err = decodeMise(resolve(value))
			}
		case "files":
			if err = value.Decode(&c.Files); err == nil && len(c.Files) == 0 {
				err = fmt.Errorf("line %d: files is empty; leave it out if the check needs all of them", key.Line)
			}
		case "needs":
			err = value.Decode(&c.Needs)
		case "env":
			c.Env = []string{}
			err = value.Decode(&c.Env)
		case "limit":
			if err = value.Decode(&c.Limit); err == nil && c.Limit <= 0 {
				err = fmt.Errorf("line %d: limit is how long the check can run, such as 20m", key.Line)
			}
		case "with":
			err = value.Decode(&c.With)
		case "anywhere":
			err = value.Decode(&c.Anywhere)
		case "tests":
			if err = value.Decode(&c.Tests); err == nil && c.Tests == "" {
				err = fmt.Errorf("line %d: tests is where the command writes its test report, such as junit.xml", key.Line)
			}
		default:
			err = fmt.Errorf("line %d: a check has no field %q", key.Line, key.Value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c Check) validate() error {
	if c.Run == "" {
		return errors.New("has no command")
	}
	if err := validPatterns(c.Files); err != nil {
		return fmt.Errorf("files %w", err)
	}
	if c.Tests != "" {
		if err := validPatterns([]string{c.Tests}); err != nil {
			return fmt.Errorf("tests %w", err)
		}
		if _, err := path.Match(c.Tests, ""); err != nil || strings.HasPrefix(c.Tests, "!") || strings.HasSuffix(c.Tests, "/") {
			return fmt.Errorf("tests can't be %q: it is the path of a report, such as build/junit.xml or reports/*.xml", c.Tests)
		}
	}
	for _, name := range c.Env {
		if !validVariable.MatchString(name) {
			return fmt.Errorf("can't use %q in its env: it lists names of variables, without values", name)
		}
	}
	return nil
}

func validPatterns(patterns []string) error {
	for _, pattern := range patterns {
		p := strings.TrimSuffix(strings.TrimPrefix(pattern, "!"), "/")
		if p == "" || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
			return fmt.Errorf("can't have %q: patterns are paths from the top of the repository", pattern)
		}
	}
	return nil
}

var validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c Check) Equal(other Check) bool {
	return c.Script() == other.Script() && slices.Equal(c.Files, other.Files) && slices.Equal(c.Needs, other.Needs) &&
		(c.Env == nil) == (other.Env == nil) && slices.Equal(c.Env, other.Env)
}

// Asks identifies what the check finds out. Two checks can run the same command on
// different files.
func (c Check) Asks() string {
	asks := c.Command()
	if len(c.Files) > 0 {
		asks += fmt.Sprintf("\n# sees only %q", c.Files)
	}
	return asks
}

// Command is what evidence is about, besides files: what runs, and which variables it
// gets if it declares them. Their values aren't in it, just like versions of tools.
func (c Check) Command() string {
	command := c.Script()
	if len(c.Needs) > 0 {
		command += fmt.Sprintf("\n# needs %q", c.Needs)
	}
	if c.Env != nil {
		command += fmt.Sprintf("\n# gets only %q", c.Env)
	}
	return command
}

// Before returns the stage that commits have to pass before they reach another.
func (c *Config) Before(stage Stage) (Stage, bool) {
	i := slices.IndexFunc(c.Stages, func(s Stage) bool { return s.Name == stage.Name })
	if i < 1 {
		return Stage{}, false
	}
	return c.Stages[i-1], true
}
