package setup

import (
	"encoding/json"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// tools adds the usual checks of the tools that a project uses at its top.
func (d *Draft) tools(files fs.FS) {
	text := func(name string) string {
		data, _ := fs.ReadFile(files, name)
		return string(data)
	}
	has := func(name string) bool {
		_, err := fs.Stat(files, name)
		return err == nil
	}
	tasks := func(from, run string, found []string) {
		for _, want := range []string{"check", "lint", "typecheck", "fmt:check", "format:check", "build", "test", "test:all"} {
			if slices.Contains(found, want) && (want != "test" || !slices.Contains(found, "test:all")) {
				d.Add(Check{Name: strings.ReplaceAll(want, ":", "-"), Run: run + want, From: from})
			}
		}
	}
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		var found []string
		for _, m := range miseTask.FindAllStringSubmatch(text(name), -1) {
			found = append(found, m[1]+m[2])
		}
		tasks(name, "mise run ", found)
	}
	if len(d.Checks) > 0 {
		return // those cover the rest
	}
	if data := text("package.json"); data != "" {
		var p struct{ Scripts map[string]string }
		json.Unmarshal([]byte(data), &p)
		if strings.Contains(p.Scripts["test"], "no test specified") {
			delete(p.Scripts, "test") // what npm init writes
		}
		run := "npm ci && npm run "
		switch {
		case has("pnpm-lock.yaml"):
			run = "pnpm install --frozen-lockfile && pnpm run "
		case has("yarn.lock"):
			run = "yarn install --immutable && yarn run "
		case has("bun.lock"), has("bun.lockb"):
			run = "bun install --frozen-lockfile && bun run "
		case !has("package-lock.json"):
			run = "npm install && npm run "
		}
		tasks("package.json", run, slices.Sorted(maps.Keys(p.Scripts)))
	}
	if has("go.mod") {
		d.Add(Check{"vet", "go vet ./...", "go.mod"})
		d.Add(Check{"test", "go test ./...", "go.mod"})
	}
	if has("Cargo.toml") {
		d.Add(Check{"clippy", "cargo clippy --all-targets -- -D warnings", "Cargo.toml"})
		d.Add(Check{"test", "cargo test", "Cargo.toml"})
	}
	if len(d.Checks) == 0 {
		var found []string
		for _, m := range makeTarget.FindAllStringSubmatch(text("Makefile"), -1) {
			found = append(found, m[1])
		}
		tasks("Makefile", "make ", found)
	}
}

var (
	miseTask   = regexp.MustCompile(`(?m)^\s*\[tasks\.(?:"([^"]+)"|([\w-]+))\]`)
	makeTarget = regexp.MustCompile(`(?m)^([\w-]+):(?:[^=]|$)`)
)
