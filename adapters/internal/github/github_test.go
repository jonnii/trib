package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
	pulls, err := (Repo{srv.URL, "secret"}).OpenPulls(context.Background())
	if err != nil || len(pulls) != perPage+1 {
		t.Errorf("got %d, %v", len(pulls), err)
	}
	if _, err := (Repo{srv.URL, ""}).OpenPulls(context.Background()); err == nil || !strings.Contains(err.Error(), "Bad credentials") {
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
