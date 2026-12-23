package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

// answers has the fields of GitHub's own answers that matter.
var answers = map[string]string{
	"/pulls": `[
  {"number": 9, "title": "Fork", "head": {"ref": "work", "repo": {"full_name": "someone/fork"}}, "base": {"ref": "main", "repo": {"full_name": "o/r"}}},
  {"number": 8, "title": "Elsewhere", "head": {"ref": "work", "repo": {"full_name": "o/r"}}, "base": {"ref": "release", "repo": {"full_name": "o/r"}}},
  {"number": 7, "title": "Work", "html_url": "https://github.com/o/r/pull/7", "user": {"login": "ann", "type": "User"},
   "head": {"ref": "work", "repo": {"full_name": "o/r"}}, "base": {"ref": "main", "repo": {"full_name": "o/r"}}},
  {"number": 6, "title": "Mine", "draft": true, "user": {"login": "ann", "type": "User"},
   "head": {"ref": "mine", "repo": {"full_name": "o/r"}}, "base": {"ref": "work", "repo": {"full_name": "o/r"}}}
]`,
	"/pulls/7/reviews": `[
  {"user": {"login": "bo", "type": "User"}, "state": "CHANGES_REQUESTED", "commit_id": "c1"},
  {"user": {"login": "cy", "type": "User"}, "state": "APPROVED", "commit_id": "c1"},
  {"user": {"login": "di", "type": "User"}, "state": "DISMISSED", "commit_id": "c1"},
  {"user": {"login": "bo", "type": "User"}, "state": "APPROVED", "commit_id": "c2"},
  {"user": {"login": "bo", "type": "User"}, "state": "COMMENTED", "body": "nice", "commit_id": "c3"},
  {"user": {"login": "bo", "type": "User"}, "state": "PENDING", "commit_id": "c3"},
  {"user": {"login": "robot[bot]", "type": "Bot"}, "state": "APPROVED", "commit_id": "c3"},
  {"user": null, "state": "APPROVED", "commit_id": "c3"}
]`,
	"/pulls/6/reviews": `[
  {"user": {"login": "bo", "type": "User"}, "state": "COMMENTED", "body": "/approve", "commit_id": "c4"},
  {"user": {"login": "ann", "type": "User"}, "state": "COMMENTED", "body": "/approved of by nobody", "commit_id": "c4"},
  {"user": {"login": "ann", "type": "User"}, "state": "COMMENTED", "body": "/approve\nthanks", "commit_id": "c5"}
]`,
	"/collaborators/ann/permission": `{"permission": "admin"}`,
	"/collaborators/bo/permission":  `{"permission": "write"}`,
	"/collaborators/cy/permission":  `{"permission": "read"}`,
}

func serve(t *testing.T, answers map[string]string) github.Repo {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := answers[r.URL.Path]; ok {
			fmt.Fprint(w, a)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message": "Not Found"}`)
	}))
	t.Cleanup(srv.Close)
	return github.Repo{API: srv.URL}
}

func TestPulls(t *testing.T) {
	got, err := answer(context.Background(), serve(t, answers), adapter.PullsRequest{Target: "main", Branches: []string{"mine", "none", "work"}})
	if err != nil {
		t.Fatal(err)
	}
	want := adapter.PullsAnswer{Pulls: []adapter.Pull{
		{Branch: "mine", Into: "work", Number: 6, Title: "Mine", Draft: true, Reviews: []adapter.Review{{By: "ann", Says: "approved", Commit: "c5"}}},
		{Branch: "work", Into: "main", Number: 7, Title: "Work", URL: "https://github.com/o/r/pull/7", Reviews: []adapter.Review{{By: "bo", Says: "approved", Commit: "c2"}}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// Not knowing the reviews isn't the same as there being none.
func TestMissingReviewsAreAnError(t *testing.T) {
	repo := serve(t, map[string]string{"/pulls": answers["/pulls"]})
	if got, err := answer(context.Background(), repo, adapter.PullsRequest{Target: "main", Branches: []string{"work"}}); err == nil {
		t.Errorf("got %+v", got)
	}
}
