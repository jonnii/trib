package cli

import (
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
)

func TestWriteExplanation(t *testing.T) {
	e := &engine.Explanation{Branch: "origin/main", Commit: "0123456789", Breaks: []engine.Break{}}
	render := func(only string, json bool) string {
		t.Helper()
		var out strings.Builder
		if err := writeExplanation(&out, e, only, json); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := render("", false); got != "nothing is broken on origin/main at 01234567\n" {
		t.Fatal(got)
	}
	if got := render("topic", false); got != "nothing about topic is broken\n" {
		t.Fatal(got)
	}
	if got := render("", true); got != `{
  "repo": "",
  "branch": "origin/main",
  "commit": "0123456789",
  "taken": "0001-01-01T00:00:00Z",
  "breaks": []
}
` {
		t.Fatal(got)
	}
	e.Breaks = []engine.Break{
		{Kind: "broken", Why: "good failed on origin/main", Suspects: []engine.Commit{{SHA: "abc", Title: "add broken", Author: "t"}}, Output: "it is broken\n", Reproduce: []string{"git switch -c mend-abc"}},
		{Kind: "handed-back", Why: "conflict"},
	}
	if got := render("", false); got != `BROKEN: good failed on origin/main

  it could be:
    abc add broken (t)

  output:
    it is broken

  to reproduce it:
    git switch -c mend-abc

HANDED BACK: conflict
` {
		t.Fatal(got)
	}
}
