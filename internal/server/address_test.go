package server

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A path that only one of them knows would work until somebody reloads the page.
func TestThePageAndItsScriptKnowTheSamePaths(t *testing.T) {
	script, err := fs.ReadFile(Files(), "address.js")
	if err != nil {
		t.Fatal(err)
	}
	pathsIn := func(name string) (paths []string) {
		_, text, _ := strings.Cut(string(script), "const "+name+" = {")
		text, _, _ = strings.Cut(text, "}")
		for _, m := range regexp.MustCompile(`: "([^"]+)"`).FindAllStringSubmatch(text, -1) {
			paths = append(paths, m[1])
		}
		slices.Sort(paths)
		return paths
	}
	if got, want := slices.Sorted(slices.Values(places)), pathsIn("places"); !slices.Equal(got, want) {
		t.Errorf("trib serve has the places %q, and address.js %q", got, want)
	}
	want := append(pathsIn("kinds"), "promote") // a stage and a commit follow that
	slices.Sort(want)
	if got := slices.Sorted(slices.Values(kinds)); !slices.Equal(got, want) {
		t.Errorf("trib serve has the kinds %q, and address.js %q", got, want)
	}
}

func TestPeopleOnlyComeBackToThePage(t *testing.T) {
	for address, want := range map[string]string{
		"/": "/", "/?find=a+b": "/?find=a+b", "/landing": "/landing", "/workers": "/workers", "/promote/production/74d9?me=ann": "/promote/production/74d9?me=ann",
		"/workers/a%20b/c": "/workers/a%20b/c",
		"":                 "", "/promote": "", "/landing/x": "", "/status.json": "", "landing": "", "//evil.example/landing": "", "//landing": "",
		"https://evil.example/landing": "", `/\evil.example`: "", "/sign-in": "", "javascript:alert(1)": "",
	} {
		if got := viewOf(address); got != want {
			t.Errorf("%q leads to %q, want %q", address, got, want)
		}
	}
}

func TestThePageFindsItsFiles(t *testing.T) {
	for path, want := range map[string]string{"/": "./", "/landing": "./", "/stages/fast": "../", "/promote/production/74d9": "../../"} {
		if got := toRoot(path); got != want {
			t.Errorf("from %s it is %q, want %q", path, got, want)
		}
	}
}
