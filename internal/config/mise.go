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
	return strings.HasPrefix(command, misePrefix)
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
