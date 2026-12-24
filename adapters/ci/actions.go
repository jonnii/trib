package ci

import (
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jonnii/trib/internal/setup"
	"go.yaml.in/yaml/v3"
)

// gitHubActions drafts checks from the workflows that run for changes.
func gitHubActions(files fs.FS, d *setup.Draft) error {
	names, _ := fs.Glob(files, ".github/workflows/*.y*ml")
	for _, name := range names {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		var w workflow
		if yaml.Unmarshal(data, &w) != nil || !w.checksChanges() {
			continue // GitHub says what is wrong with it
		}
		w.read(name, d)
	}
	return nil
}

type workflow struct {
	On       yaml.Node         `yaml:"on"`
	Env      map[string]string `yaml:"env"`
	Defaults defaults          `yaml:"defaults"`
	Jobs     yaml.Node         `yaml:"jobs"` // a node, to keep their order
}

type defaults struct {
	Run struct {
		Directory string `yaml:"working-directory"`
	} `yaml:"run"`
}

type job struct {
	If       string               `yaml:"if"`
	Env      map[string]string    `yaml:"env"`
	Defaults defaults             `yaml:"defaults"`
	Services map[string]yaml.Node `yaml:"services"`
	Steps    []step               `yaml:"steps"`
}

type step struct {
	Name      string            `yaml:"name"`
	Uses      string            `yaml:"uses"`
	Run       string            `yaml:"run"`
	If        string            `yaml:"if"`
	Env       map[string]string `yaml:"env"`
	Directory string            `yaml:"working-directory"`
	Shell     string            `yaml:"shell"`
	Continues yaml.Node         `yaml:"continue-on-error"`
}

// checksChanges says whether a workflow runs for pushes to branches or for pull requests.
func (w workflow) checksChanges() bool {
	on := &w.On
	switch on.Kind {
	case yaml.DocumentNode, yaml.AliasNode:
		return false
	case yaml.ScalarNode:
		return on.Value == "push" || on.Value == "pull_request"
	case yaml.SequenceNode:
		return slices.ContainsFunc(on.Content, func(n *yaml.Node) bool { return n.Value == "push" || n.Value == "pull_request" })
	case yaml.MappingNode:
		for i := 0; i+1 < len(on.Content); i += 2 {
			switch on.Content[i].Value {
			case "pull_request":
				return true
			case "push":
				var push map[string]yaml.Node
				on.Content[i+1].Decode(&push)
				_, tags := push["tags"]
				_, branches := push["branches"]
				if branches || !tags { // only tags is a release
					return true
				}
			}
		}
	}
	return false
}

var (
	// words that say what a command is for, looked for as whole words.
	checkWords = regexp.MustCompile(`(?i)\b(tests?|checks?|lint|vet|clippy|fmt|format|typecheck|tsc|build|pytest|ruff|mypy|eslint|knip|verify|nextest|rspec|gotestsum|golangci-lint)\b`)
	setupWords = regexp.MustCompile(`(?i)\b(install|setup|ci|download|restore|sync|migrate|generate)\b`)
	// what only makes sense on a machine that GitHub throws away
	machineWords = regexp.MustCompile(`\b(sudo|apt-get|apt|brew|corepack)\b|--global\b|--with-deps\b|\s-g\b|\$GITHUB_`)
	publishWords = regexp.MustCompile(`(?i)\b(deploy|publish|release|upload|docker (build|push|login)|git push|gh)\b`)
	storeWords   = regexp.MustCompile(`(?i)\b(db|database|migrate|sql|postgres\w*|mysql|redis|mongo\w*|localhost|127\.0\.0\.1)\b`)
	// a program that goes on in the background, often on a port that another check wants too
	background = regexp.MustCompile(`(?m)[^&>]&\s*$`)
)

// read adds the checks of a workflow to a draft. A check gets the setup steps before it in its job,
// because it starts from nothing.
func (w workflow) read(file string, d *setup.Draft) {
	if w.Jobs.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(w.Jobs.Content); i += 2 {
		var j job
		if w.Jobs.Content[i+1].Decode(&j) != nil {
			continue
		}
		var before []string
		for _, s := range j.Steps {
			run := strings.TrimSpace(s.Run)
			from := file + ", job " + w.Jobs.Content[i].Value
			if action, _, _ := strings.Cut(s.Uses, "@"); checkWords.MatchString(action) && !setupWords.MatchString(action) {
				d.Skip(s.Uses, from, "it's a GitHub action, so add the command that it runs")
			}
			if run == "" || truthy(s.Continues) || publishWords.MatchString(run) {
				continue
			}
			first := setup.FirstLine(run)
			// "check" in the name of a setup step doesn't make it one, but "npm ci" is no test.
			isSetup := setupWords.MatchString(first) && !checkWords.MatchString(first) || strings.HasPrefix(first, "go mod")
			if !isSetup && !checkWords.MatchString(run) {
				continue
			}
			if isSetup && machineWords.MatchString(run) {
				continue
			}
			env, needs := s.environment(w.Env, j.Env)
			why := ""
			switch {
			case strings.Contains(run+needs, "${{"):
				why = "it uses values that only GitHub has"
			case s.If != "" || j.If != "" && !strings.Contains(j.If, "pull_request"):
				why = "it only runs under some conditions"
			case s.Shell != "" && s.Shell != "bash" && s.Shell != "sh":
				why = "it needs the shell " + s.Shell
			case background.MatchString(run):
				why = "it starts something in the background, which can get in the way of other checks"
			case len(j.Services) > 0 && storeWords.MatchString(run+" "+needs):
				why = "it seems to need " + strings.Join(sorted(j.Services), " and ") + ", which trib doesn't start"
			case machineWords.MatchString(run):
				why = "it changes the machine it runs on"
			}
			if why != "" {
				if !isSetup {
					d.Skip(run, from, why)
				}
				continue
			}
			run = wrap(run, firstOf(s.Directory, j.Defaults.Run.Directory, w.Defaults.Run.Directory), env, s.Shell == "bash")
			if isSetup {
				before = append(before, run)
				continue
			}
			d.Add(setup.Check{Name: nameOf(s, first), Run: join(append(slices.Clone(before), run)), From: from})
		}
	}
}

// environment returns the variables of a step as the start of a command, and their values.
func (s step) environment(outer ...map[string]string) (prefix, values string) {
	all := map[string]string{}
	for _, vars := range append(outer, s.Env) {
		maps.Copy(all, vars)
	}
	for _, k := range sorted(all) {
		prefix += fmt.Sprintf("export %s='%s'; ", k, strings.ReplaceAll(all[k], "'", `'\''`))
		values += " " + all[k]
	}
	return prefix, values
}

// wrap makes a step's command one that doesn't affect the ones after it.
func wrap(run, dir, env string, bash bool) string {
	lines := strings.Contains(run, "\n")
	// GitHub stops at the first command that fails, and uses bash. trib uses sh.
	if bash || bashOnly.MatchString(run) {
		run = "bash -eo pipefail -c " + quote(run)
		lines = false
	}
	if dir = path.Clean(dir); dir != "." {
		if lines {
			run = "cd " + quote(dir) + "\n" + run
		} else {
			run = "cd " + quote(dir) + " && " + run
		}
	}
	if lines {
		run = "set -e\n" + run
	}
	if env != "" {
		run = env + run
	}
	return run
}

// bashOnly finds what sh doesn't have in every system.
var bashOnly = regexp.MustCompile(`\[\[|pipefail|[<>]\(|\w=\(|<<<`)

// join runs commands after each other, each from the top of the checkout.
func join(runs []string) string {
	if len(runs) == 1 {
		return runs[0]
	}
	lines := false
	for i, r := range runs {
		if strings.Contains(r, "\n") {
			lines = true
			runs[i] = "(\n" + r + "\n)"
		} else if strings.HasPrefix(r, "cd ") || strings.HasPrefix(r, "export ") {
			runs[i] = "(" + r + ")"
		}
	}
	if lines {
		return "set -e\n" + strings.Join(runs, "\n")
	}
	return strings.Join(runs, " && ")
}

var plain = regexp.MustCompile(`^[\w./-]+$`)

func quote(s string) string {
	if plain.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var (
	taskOf  = regexp.MustCompile(`^(?:mise (?:run|r)|npm run|pnpm run|yarn run|bun run|yarn|make|just|task) ([\w:.-]+)`)
	notName = regexp.MustCompile(`[^a-z0-9]+`)
)

// nameOf names a check after the task it runs, or else as its step is.
func nameOf(s step, run string) string {
	name := s.Name
	if m := taskOf.FindStringSubmatch(run); m != nil {
		name = m[1]
	}
	if name == "" {
		words := strings.Fields(run)
		name = strings.Join(words[:min(2, len(words))], " ")
	}
	name = strings.TrimPrefix(strings.Trim(notName.ReplaceAllString(strings.ToLower(name), "-"), "-"), "run-")
	if len(name) > 24 {
		if cut := strings.LastIndexByte(name[:25], '-'); cut > 0 {
			name = name[:cut]
		} else {
			name = name[:24]
		}
	}
	if name == "" {
		return "check"
	}
	return name
}

func truthy(n yaml.Node) bool { return n.Kind != 0 && n.Value != "false" }

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func sorted[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
