package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/skills"
)

// project writes files to a new folder and runs Init there.
func project(t *testing.T, files map[string]string) (dir, said string, err error) {
	t.Helper()
	dir = t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	err = Init(dir, &out)
	return dir, out.String(), err
}

func parsed(t *testing.T, dir string) *config.Config {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, config.File))
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Parse(data)
	if err != nil {
		t.Fatalf("%v in\n%s", err, data)
	}
	return c
}

func wantChecks(t *testing.T, c *config.Config, want map[string]string) {
	t.Helper()
	for name, run := range want {
		if got := c.Checks[name].Run; got != run {
			t.Errorf("check %s runs %q, not %q", name, got, run)
		}
	}
	if len(c.Checks) != len(want) || len(c.Stages) != 1 || len(c.Stages[0].Checks) != len(want) {
		t.Errorf("got %v in %v", c.Checks, c.Stages)
	}
}

func TestDraftsFromTools(t *testing.T) {
	for name, tt := range map[string]struct {
		files, want map[string]string
	}{
		"mise": {map[string]string{"mise.toml": "[tasks.check]\nrun = 'x'\n[tasks.\"test:all\"]\n[tasks.test]\n[tasks.dev]\n", "go.mod": ""},
			map[string]string{"check": `export MISE_TRUSTED_CONFIG_PATHS="$(pwd -P)" && mise run --force check`, "test-all": `export MISE_TRUSTED_CONFIG_PATHS="$(pwd -P)" && mise run --force test:all`}},
		"npm": {map[string]string{"package.json": `{"scripts": {"test": "x", "lint": "y", "dev": "z"}}`, "pnpm-lock.yaml": ""},
			map[string]string{"test": "pnpm install --frozen-lockfile && pnpm run test", "lint": "pnpm install --frozen-lockfile && pnpm run lint"}},
		"go and rust": {map[string]string{"go.mod": "", "Cargo.toml": "", "package.json": `{"scripts": {"test": "echo \"Error: no test specified\" && exit 1"}}`},
			map[string]string{"vet": "go vet ./...", "test": "go test ./...", "clippy": "cargo clippy --all-targets -- -D warnings", "test-2": "cargo test"}},
		"make": {map[string]string{"Makefile": "test: build\n\tx\nlint:\n\ty\ncheck := no\n"},
			map[string]string{"test": "make test", "lint": "make lint"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _, err := project(t, tt.files)
			if err != nil {
				t.Fatal(err)
			}
			wantChecks(t, parsed(t, dir), tt.want)
		})
	}
}

func TestInitKeepsWhatIsThere(t *testing.T) {
	dir, said, err := project(t, map[string]string{config.File: "mine", skillFiles[0]: "mine too", "go.mod": ""})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{config.File: "mine", skillFiles[0]: "mine too", skillFiles[1]: skills.Trib} {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
			t.Errorf("%s = %q", name, got)
		}
	}
	if !strings.Contains(said, skillFiles[0]+" differs") || !strings.Contains(said, "git add "+skillFiles[1]+"\n") {
		t.Error(said)
	}
}

func TestInitSaysWhenThereIsNothingToGoBy(t *testing.T) {
	dir, _, err := project(t, nil)
	if !errors.Is(err, ErrNothing) {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestInitStaysInTheRepository(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), nil, 0o644)
	if err := os.Symlink(outside, filepath.Join(dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, new(strings.Builder)); err == nil {
		t.Error("wrote through a link that leads out of the repository")
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("wrote %v", left)
	}
}

func TestExplicitMiseTasks(t *testing.T) {
	dir := t.TempDir()
	var out strings.Builder
	if err := Init(dir, &out, Mise([]string{"check:go", "web:install,check:web", "check:vhs"})); err != nil {
		t.Fatal(err)
	}
	c := parsed(t, dir)
	if strings.Join(c.Stages[0].Checks, ",") != "check-go,check-web,check-vhs" ||
		strings.Join(c.Checks["check-web"].Mise, ",") != "web:install,check:web" ||
		strings.Contains(out.String(), "mise settings") {
		t.Fatalf("%+v\n%s", c, out.String())
	}
}
