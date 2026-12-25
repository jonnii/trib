package engine

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageAsksRefusesRedirects(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != AskedPath {
			t.Errorf("followed redirect to %q", r.URL.Path)
			return
		}
		user, password, ok := r.BasicAuth()
		if !ok || user != "trib-watch" || password != "secret" {
			t.Error("expected watcher credentials")
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer page.Close()
	client, err := newPageAsks(page.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.stageAsks(t.Context()); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("expected redirect refusal, got %v", err)
	}
}
