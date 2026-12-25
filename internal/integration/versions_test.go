package integration

import (
	"os"
	"regexp"
	"testing"
)

// Worker images bundle the same versions that mise supplies locally.
func TestGoVersionsAgree(t *testing.T) {
	checkVersions(t, "Go", map[string]string{
		"mise.toml":                `(?m)^go = "([0-9.]+)"`,
		"go.mod":                   `(?m)^go ([0-9.]+)$`,
		"deploy/Dockerfile":        `(?m)^FROM golang:([0-9.]+)`,
		"deploy/images/Dockerfile": `(?m)golang:([0-9.]+)`,
	})
}

func TestLintVersionsAgree(t *testing.T) {
	checkVersions(t, "golangci-lint", map[string]string{
		"mise.toml":         `(?m)^golangci-lint = "([0-9.]+)"`,
		"script/lint":       `(?m)^version=([0-9.]+)$`,
		"deploy/Dockerfile": `golangci/golangci-lint:v([0-9.]+) `,
	})
}

func checkVersions(t *testing.T, tool string, patterns map[string]string) {
	t.Helper()
	versions := map[string]string{}
	for file, pattern := range patterns {
		data, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		match := regexp.MustCompile(pattern).FindSubmatch(data)
		if match == nil {
			t.Fatalf("no %s version found in %s", tool, file)
		}
		versions[file] = string(match[1])
	}
	for file, version := range versions {
		if version != versions["mise.toml"] {
			t.Errorf("%s has %s %s, but mise.toml has %s", file, tool, version, versions["mise.toml"])
		}
	}
}
