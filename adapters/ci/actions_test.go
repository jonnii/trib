package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/setup"
)

func TestDraftsWhatGitHubRuns(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"go.mod": "module x\n", // GitHub's commands win over this
		".github/workflows/ci.yml": `
on: {pull_request: , push: {branches: [main]}}
jobs:
  all:
    services: {postgres: {image: postgres}}
    steps:
      - uses: actions/checkout@v7
      - uses: golangci/golangci-lint-action@v9
      - run: sudo apt-get install -y poppler
      - run: npm ci
        working-directory: web
      - run: mise run test:all
      - {name: Unit tests, run: npm test, working-directory: web, env: {MODE: it's on}}
      - run: make test-db DATABASE=postgres://localhost
      - run: test "${{ github.ref }}" = refs/heads/main
      - run: npm run lint
        continue-on-error: true
      - run: |
          ./server &
          ./test-pages
      - name: Build both
        run: |
          false
          make build
`,
		".github/workflows/release.yml": "on: {push: {tags: ['v*']}}\njobs: {a: {steps: [{run: make test-release}]}}\n",
	} {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	if err := setup.Init(dir, &out, Sources...); err != nil {
		t.Fatal(err)
	}
	said := out.String()
	data, err := os.ReadFile(filepath.Join(dir, config.File))
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"test-all":   "(cd web && npm ci) && mise run test:all",
		"unit-tests": `(cd web && npm ci) && (export MODE='it'\''s on'; cd web && npm test)`,
		"build-both": "set -e\n(cd web && npm ci)\n(\nset -e\nfalse\nmake build\n)",
	}
	for name, run := range want {
		if got := c.Checks[name].Run; got != run {
			t.Errorf("check %s runs %q, not %q", name, got, run)
		}
	}
	if len(c.Checks) != len(want) {
		t.Errorf("got %v", c.Checks)
	}
	for _, want := range []string{"golangci-lint-action@v9\n      it's a GitHub action", "it seems to need postgres",
		"values that only GitHub has", "in the background", "mise settings add trusted_config_paths"} {
		if !strings.Contains(said, want) {
			t.Errorf("didn't say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "release") {
		t.Errorf("a release isn't a check:\n%s", said)
	}
}

// What comes out of several steps has to fail if one of them does.
func TestStepsStopAtTheFirstFailure(t *testing.T) {
	run := func(command string) error {
		cmd := exec.Command("sh", "-c", command)
		cmd.Dir = t.TempDir()
		if err := os.Mkdir(filepath.Join(cmd.Dir, "a b"), 0o755); err != nil {
			t.Fatal(err)
		}
		return cmd.Run()
	}
	for _, bash := range []bool{false, true} {
		for _, dir := range []string{"", "a b"} {
			good, bad := wrap("true\ntrue", dir, "", bash), wrap("false\ntrue", dir, "", bash)
			if err := run(join([]string{good, "true", good})); err != nil {
				t.Errorf("bash %v in %q: %v", bash, dir, err)
			}
			for _, steps := range [][]string{{bad, good}, {good, bad}, {bad}, {"false", good}} {
				if command := join(steps); run(command) == nil {
					t.Errorf("bash %v in %q passes: %s", bash, dir, command)
				}
			}
		}
	}
	if run(wrap("true\ntrue", "missing", "", false)) == nil {
		t.Error("passes in a folder that isn't there")
	}
}
