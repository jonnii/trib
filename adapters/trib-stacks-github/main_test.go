package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

// answer has the fields of GitHub's own answer that matter, as it was for
// getstackit/stackit on 2026-12-23, and a few cases that weren't there.
const answer = `[
  {"number": 9, "head": {"ref": "cli", "repo": {"full_name": "someone/fork"}}, "base": {"ref": "main", "repo": {"full_name": "o/r"}}},
  {"number": 8, "head": {"ref": "cli", "repo": {"full_name": "o/r"}}, "base": {"ref": "release", "repo": {"full_name": "o/r"}}},
  {"number": 7, "head": {"ref": "gone", "repo": null}, "base": {"ref": "main", "repo": {"full_name": "o/r"}}},
  {"number": 3, "head": {"ref": "cli", "repo": {"full_name": "o/r"}}, "base": {"ref": "report", "repo": {"full_name": "o/r"}},
   "stack": {"id": 5488419, "number": 4, "position": 2, "size": 2, "base": {"ref": "main", "sha": "7db9f1c0"}}},
  {"number": 2, "head": {"ref": "report", "repo": {"full_name": "o/r"}}, "base": {"ref": "main", "repo": {"full_name": "o/r"}},
   "stack": {"id": 5488419, "number": 4, "position": 1, "size": 2, "base": {"ref": "main", "sha": "7db9f1c0"}}}
]`

func TestStacked(t *testing.T) {
	var pulls []github.Pull
	if err := json.Unmarshal([]byte(answer), &pulls); err != nil {
		t.Fatal(err)
	}
	got := stacked(pulls, []string{"cli", "gone", "report", "unknown"})
	want := []adapter.StackedBranch{{Name: "cli", On: "report"}, {Name: "report", On: "main"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
