package server

import (
	"testing"
	"testing/fstest"
)

func TestPageVersionIsAboutTheFiles(t *testing.T) {
	version := func(files map[string]string) string {
		m := fstest.MapFS{}
		for name, text := range files {
			m[name] = &fstest.MapFile{Data: []byte(text)}
		}
		v, err := pageVersion(m)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	was := version(map[string]string{"index.html": "a", "page.js": "b"})
	if same := version(map[string]string{"page.js": "b", "index.html": "a"}); same != was {
		t.Errorf("the same files are %s and %s", was, same)
	}
	for name, files := range map[string]map[string]string{
		"changed": {"index.html": "a", "page.js": "c"},
		"renamed": {"index.html": "a", "river.js": "b"},
		"added":   {"index.html": "a", "page.js": "b", "river.js": ""},
	} {
		if version(files) == was {
			t.Errorf("%s files are the same version", name)
		}
	}
}
