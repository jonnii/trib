package integration

import (
	"os"
	"regexp"
	"testing"
)

// The Go version is written in several places that can't read it from each other.
func TestGoVersionsAgree(t *testing.T) {
	versions := map[string]string{}
	for file, pattern := range map[string]string{
		"mise.toml":                `(?m)^go = "([0-9.]+)"`,
		"go.mod":                   `(?m)^go ([0-9.]+)$`,
		"deploy/Dockerfile":        `(?m)^FROM golang:([0-9.]+)`,
		"deploy/images/Dockerfile": `(?m)golang:([0-9.]+)`,
	} {
		data, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		match := regexp.MustCompile(pattern).FindSubmatch(data)
		if match == nil {
			t.Fatalf("no Go version found in %s", file)
		}
		versions[file] = string(match[1])
	}
	for file, version := range versions {
		if version != versions["mise.toml"] {
			t.Errorf("%s has Go %s, but mise.toml has %s", file, version, versions["mise.toml"])
		}
	}
}
