package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jonnii/trib/adapter"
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
	var pulls []pull
	if err := json.Unmarshal([]byte(answer), &pulls); err != nil {
		t.Fatal(err)
	}
	got := stacked(pulls, []string{"cli", "gone", "report", "unknown"})
	want := []adapter.StackedBranch{{Name: "cli", On: "report"}, {Name: "report", On: "main"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestOpenPullsReadsEveryPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"message": "Bad credentials"}`)
			return
		}
		n := perPage
		if r.URL.Query().Get("page") == "2" {
			n = 1
		}
		fmt.Fprint(w, "["+strings.TrimSuffix(strings.Repeat("{},", n), ",")+"]")
	}))
	defer srv.Close()
	pulls, err := openPulls(context.Background(), srv.URL, "secret")
	if err != nil || len(pulls) != perPage+1 {
		t.Errorf("got %d, %v", len(pulls), err)
	}
	if _, err := openPulls(context.Background(), srv.URL, ""); err == nil || !strings.Contains(err.Error(), "Bad credentials") {
		t.Errorf("err = %v", err)
	}
}

func TestFindingTheRepository(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/o/r.git":           "https://api.github.com/repos/o/r",
		"https://user:pass@github.com/o/r":     "https://api.github.com/repos/o/r",
		"git@github.com:o/r.git":               "https://api.github.com/repos/o/r",
		"ssh://git@ssh.github.com:443/o/r.git": "https://api.github.com/repos/o/r",
		"https://github.example.com/o/r.git":   "https://github.example.com/api/v3/repos/o/r",
		"/srv/git/r.git":                       "",
		"https://gitlab.example.com/a/b/c.git": "",
	} {
		repo, err := parseRemote(remote)
		got := ""
		if err == nil {
			got, err = apiURL(repo)
		}
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%s: got %q, %v, want %q", remote, got, err, want)
		}
	}
	if got, err := apiURL("o/r"); err != nil || got != "https://api.github.com/repos/o/r" {
		t.Errorf("GH_REPO: %q, %v", got, err)
	}
}
