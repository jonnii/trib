package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Params are the parameters of a check's command, by name.
type Params map[string]string

func (p *Params) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: parameters need a name and a value each, such as budget: 1m", node.Line)
	}
	*p = Params{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], resolve(node.Content[i+1])
		if !validVariable.MatchString(key.Value) {
			return fmt.Errorf("line %d: %q can't be a parameter, because it becomes a variable of the shell", key.Line, key.Value)
		}
		if value.Kind != yaml.ScalarNode || value.ShortTag() == "!!null" {
			return fmt.Errorf("line %d: the parameter %s needs a single value", key.Line, key.Value)
		}
		if _, twice := (*p)[key.Value]; twice {
			return fmt.Errorf("line %d: the parameter %s is set twice", key.Line, key.Value)
		}
		(*p)[key.Value] = value.Value // as it is written, so 1.10 stays that
	}
	return nil
}

func (p Params) String() string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(p)) {
		parts = append(parts, name+"="+p[name])
	}
	return strings.Join(parts, " ")
}

// Use is a check in a list of them, and the parameters that it gets there instead of its
// own. In trib.yaml it is only the name if it has none.
type Use struct {
	Name string
	With Params
}

func (u *Use) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return node.Decode(&u.Name)
	}
	if len(node.Content) != 2 {
		return fmt.Errorf("line %d: a check with parameters is an item by itself, such as {soak: {budget: 1m}}", node.Line)
	}
	u.Name = node.Content[0].Value
	return node.Content[1].Decode(&u.With)
}

func (u Use) String() string {
	if len(u.With) == 0 {
		return u.Name
	}
	return u.Name + " (" + u.With.String() + ")"
}

// HotfixRules is what a hotfix needs before it lands.
type HotfixRules struct {
	// Checks are stages or checks. The rest of what it would need runs once it has landed.
	Checks []Use `yaml:"checks"`
	// Attest has questions that whoever hands a hotfix over has to answer.
	Attest []string `yaml:"attest"`
}

// Script is what runs: the command, with its parameters in front as variables. They are
// part of it, so evidence is about them too, and workers needn't know of them.
func (c Check) Script() string {
	var script strings.Builder
	for _, name := range slices.Sorted(maps.Keys(c.With)) {
		fmt.Fprintf(&script, "export %s='%s'\n", name, strings.ReplaceAll(c.With[name], "'", `'\''`))
	}
	return script.String() + c.Run
}

// Used returns a check as a stage uses it.
func (c *Config) Used(s Stage, name string) Check {
	check := c.Checks[name]
	if len(check.Needs) > 0 {
		check.Plan = c
	}
	if i := slices.IndexFunc(s.Uses, func(u Use) bool { return u.Name == name }); i >= 0 && len(s.Uses[i].With) > 0 {
		with := Params{}
		maps.Copy(with, check.With)
		maps.Copy(with, s.Uses[i].With)
		check.With = with
	}
	return check
}

// Has says why something can't be used with the checks there are, if so.
func (c *Config) Has(u Use) error {
	check, ok := c.Checks[u.Name]
	if !ok {
		return fmt.Errorf("uses unknown check %q", u.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(u.With)) {
		if _, ok := check.With[name]; !ok {
			return fmt.Errorf("sets %s for %s, which has no such parameter; list it with its usual value in the check's with", name, u.Name)
		}
	}
	return nil
}

func (c *Config) validUses(uses []Use) error {
	seen := map[string]bool{}
	for _, use := range uses {
		if err := c.Has(use); err != nil {
			return err
		}
		if seen[use.Name] && len(use.With) > 0 {
			return fmt.Errorf("has %s more than once", use.Name)
		}
		seen[use.Name] = true
	}
	return nil
}

// validHotfix looks at the rules of a stage, by its place.
func (c *Config) validHotfix(at int) error {
	stage := c.Stages[at]
	rules := stage.Hotfix
	if stage.Environment == "" {
		return errors.New("needs the stage to have an environment, because a hotfix goes on top of what runs there")
	}
	if rules.Checks == nil && len(rules.Attest) == 0 {
		return errors.New("is empty; give it checks, questions to attest, or both")
	}
	if rules.Checks != nil && len(rules.Checks) == 0 {
		return errors.New("has no checks, so anything would pass; leave checks out if it needs all of them")
	}
	for _, use := range rules.Checks {
		i := slices.IndexFunc(c.Stages, func(s Stage) bool { return s.Name == use.Name })
		_, check := c.Checks[use.Name]
		switch {
		case i < 0 && !check:
			return fmt.Errorf("uses %q, which is neither a stage nor a check", use.Name)
		case i >= 0 && check && len(use.With) == 0 && !slices.Equal(c.Stages[i].Checks, []string{use.Name}):
			return fmt.Errorf("uses %q, which is a stage and also a check that isn't all of that stage", use.Name)
		case i >= 0 && (!check || len(use.With) == 0):
			if len(use.With) > 0 {
				return fmt.Errorf("sets parameters for %q, which is a stage; name the check instead", use.Name)
			}
			if slices.ContainsFunc(c.Stages[i].Checks, func(name string) bool { return len(c.Checks[name].Needs) > 0 }) {
				return fmt.Errorf("uses the stage %q, which has a check that needs a step, and those only run for what landed", use.Name)
			}
			if i >= at {
				return fmt.Errorf("uses the stage %q, which doesn't come before it", use.Name)
			}
			if c.Stages[i].Environment != "" {
				return fmt.Errorf("uses the stage %q, which is about an environment that a hotfix never gets to", use.Name)
			}
		default:
			if err := c.Has(use); err != nil {
				return err
			}
			if len(c.Checks[use.Name].Needs) > 0 {
				return fmt.Errorf("uses %q, which needs a step, and those only run for what landed", use.Name)
			}
			for _, s := range c.Stages {
				if s.Environment != "" && slices.Contains(s.Checks, use.Name) {
					return fmt.Errorf("uses %q, which checks what runs in %s", use.Name, s.Name)
				}
			}
		}
	}
	seen := map[string]bool{}
	for i, question := range rules.Attest {
		question = strings.Join(strings.Fields(question), " ")
		if question == "" || seen[question] {
			return errors.New("has a question to attest that is empty or there twice")
		}
		rules.Attest[i], seen[question] = question, true
	}
	return nil
}

// hotfixUses lists the checks that the rules of a stage name, with those of the stages
// among them. What is named by itself counts more than what a stage has.
func (c *Config) hotfixUses(stage Stage) (uses []Use) {
	if stage.Hotfix == nil {
		return nil
	}
	add := func(use Use, over bool) {
		i := slices.IndexFunc(uses, func(u Use) bool { return u.Name == use.Name })
		if i < 0 {
			uses = append(uses, use)
		} else if over {
			uses[i] = use
		}
	}
	for _, named := range stage.Hotfix.Checks {
		i := slices.IndexFunc(c.Stages, func(s Stage) bool { return s.Name == named.Name })
		if i < 0 || len(named.With) > 0 {
			add(named, true)
			continue
		}
		for _, use := range c.Stages[i].Uses {
			add(use, false)
		}
	}
	return uses
}

// HotfixUses lists the checks that a hotfix for a stage needs before it lands, if its
// rules say so. If they don't, it needs all of them.
func (c *Config) HotfixUses(stage Stage) (uses []Use, limited bool) {
	uses = c.hotfixUses(stage)
	return uses, len(uses) > 0
}
