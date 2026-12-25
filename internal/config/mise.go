package config

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Keep the command self-contained. It travels to workers, appears in reproduction
// instructions and identifies the evidence, including the order of setup tasks.
const misePrefix = `export MISE_TRUSTED_CONFIG_PATHS="$(pwd -P)" && mise run --force `

func RunsMise(command string) bool {
	return strings.HasPrefix(command, misePrefix) || strings.Contains(command, "'\n"+misePrefix) // after its parameters
}

// Only accept literal task names, never options, patterns or shell syntax.
var taskName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*(:[a-zA-Z0-9_][a-zA-Z0-9_.-]*)*$`)

func decodeMise(node *yaml.Node) ([]string, string, error) {
	values := []*yaml.Node{node}
	if node.Kind == yaml.SequenceNode {
		values = node.Content
	}
	if len(values) == 0 {
		return nil, "", fmt.Errorf("line %d: mise needs at least one task", node.Line)
	}
	var tasks []string
	for _, value := range values {
		task := resolve(value)
		if task.ShortTag() != "!!str" || !taskName.MatchString(task.Value) {
			return nil, "", fmt.Errorf("line %d: invalid mise task %q, expected a name such as check:web", value.Line, task.Value)
		}
		tasks = append(tasks, task.Value)
	}
	return tasks, misePrefix + strings.Join(tasks, " && mise run --force "), nil
}

// miseFiles are the files that decide which tools and tasks mise runs, in any folder,
// since a task can work in one that has its own. Most projects have only a few of them.
// https://mise.jdx.dev/configuration.html#mise-toml and
// https://mise.jdx.dev/tasks/task-configuration.html
var miseFiles = []string{
	"**/mise.toml", "**/mise.*.toml", "**/.mise.toml", "**/.mise.*.toml",
	"**/miserc.toml", "**/.miserc.toml", "**/.miserc.*.toml",
	"**/mise.lock", "**/mise.*.lock",
	"**/.mise/**", "**/.config/mise/**",
	"**/mise/config.toml", "**/mise/config.*.toml", "**/mise/conf.d/**", "**/mise/locks/**", "**/mise/tasks/**",
	"**/mise-tasks/**", "**/.mise-tasks/**",
	// Version files of other tools, which mise reads if a project turns that on. Files
	// that are mostly about something else, such as go.mod, have to be listed.
	"**/.tool-versions", "**/.*-version", "**/.python-versions", "**/.nvmrc", "**/.yvmrc", "**/.sdkmanrc",
	"**/.chezmoiversion", "**/rust-toolchain.toml",
}

// Always has patterns for the files that the check gets if they are there, whatever Files
// says. Without them, a check could go on passing on evidence from another version of a tool.
func (c Check) Always() []string {
	if len(c.Mise) == 0 {
		return nil
	}
	return miseFiles
}
