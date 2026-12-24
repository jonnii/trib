package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jonnii/trib/skills"
	"go.yaml.in/yaml/v3"
)

// The rules are the ones at https://agentskills.io/specification.
func TestSkillIsOneThatAgentsCanRead(t *testing.T) {
	parts := strings.SplitN(skills.Trib, "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		t.Fatal("no front matter")
	}
	var about map[string]string
	if err := yaml.Unmarshal([]byte(parts[1]), &about); err != nil {
		t.Fatal(err)
	}
	if n := len(about["description"]); about["name"] != "trib" || n == 0 || n > 1024 || len(about["compatibility"]) > 500 || len(about) != 3 {
		t.Errorf("front matter = %v", about)
	}
	// It would mislead if it named something that trib doesn't have.
	for _, m := range regexp.MustCompile("`trib ([a-z]+)((?: -[a-z-]+)*)").FindAllStringSubmatch(parts[2], -1) {
		if m[1] != "help" && !strings.Contains(usage, "\n  trib "+m[1]+" ") {
			t.Errorf("trib %s isn't in the help", m[1])
		}
		for flag := range strings.FieldsSeq(m[2]) {
			if !strings.Contains(usage, flag+" ") && !strings.Contains(usage, flag+"]") {
				t.Errorf("trib %s has no %s in the help", m[1], flag)
			}
		}
	}
}
