package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
)

func pageRepo(t *testing.T) (*engine.Trib, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "trib.yaml"), []byte("checks: {good: true}\nstages: [{name: fast, checks: [good]}]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "trib.yaml"}, {"-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "first"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	f, err := engine.Open(dir, io.Discard, engine.Options{Jobs: 1})
	if err != nil {
		t.Fatal(err)
	}
	return f, dir
}

func TestPageIsOnlyForThisMachine(t *testing.T) {
	f, _ := pageRepo(t)
	for _, addr := range []string{":0", "0.0.0.0:0", "192.168.1.2:0", "example.com:0"} {
		if err := server.Serve(context.Background(), f, io.Discard, "main", addr, "", "", false); err == nil {
			t.Errorf("served on %s without a login", addr)
		}
		if err := server.Serve(context.Background(), f, io.Discard, "main", addr, "guessable", "", false); err == nil {
			t.Errorf("served on %s with a short password", addr)
		}
	}
	h := server.Handler(context.Background(), f, "main", "")
	get := func(method, host, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get("GET", "attacker.example:7337", "/status.json"); w.Code != 403 {
		t.Errorf("answered another site's name with %d", w.Code)
	}
	if w := get("POST", "localhost:7337", "/status.json"); w.Code != 405 {
		t.Errorf("answered a POST with %d", w.Code)
	}
	if w := get("GET", "127.0.0.1:7337", "/"); w.Code != 200 || !strings.Contains(w.Body.String(), "page.js") {
		t.Errorf("no page: %d", w.Code)
	}
	var s struct {
		engine.Snapshot
		Page string `json:"page"`
	}
	if err := json.NewDecoder(get("GET", "localhost:7337", "/status.json").Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	if len(s.Commits) != 1 || s.Stages[0].State != "waiting" {
		t.Errorf("got %+v", s)
	}
	// Otherwise a tab would always say that it is outdated, or never.
	if w := get("GET", "localhost:7337", "/"); s.Page == "" || !strings.Contains(w.Body.String(), `data-version="`+s.Page+`"`) {
		t.Errorf("the page isn't version %q", s.Page)
	}
}

func TestPageNeedsThePassword(t *testing.T) {
	f, _ := pageRepo(t)
	const password = "a long enough password"
	h := server.Handler(context.Background(), f, "main", password)
	for given, want := range map[string]int{"": 401, "wrong": 401, password + "x": 401, password: 200} {
		for _, asks := range []string{
			"GET /", "GET /promote/production", "GET /page.js", "GET /status.json", "GET /events.json", "GET /manifest.json", "GET /releases.json", "GET /diff.txt", "GET /metrics",
			"GET /live", "GET " + engine.ChangesPath, "GET " + engine.WatchPath, "GET " + engine.AskedPath, "GET " + engine.AskedMutesPath, "GET " + engine.OutputPath,
			"POST " + engine.OutputPath, "POST " + engine.NewsPath, "POST /promote", "POST /mute", "GET /hooks/forge", "GET /nothing",
		} {
			method, path, _ := strings.Cut(asks, " ")
			if want == 200 && path != "/" && path != "/promote/production" && path != "/page.js" && path != "/status.json" {
				continue // those want more than a password, or don't end
			}
			r := httptest.NewRequest(method, path, nil)
			r.Host = "trib.example.com"
			if given != "" {
				r.SetBasicAuth("anyone", given)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("%s with password %q: got %d, want %d", path, given, w.Code, want)
			}
			if want == 401 && strings.TrimSpace(w.Body.String()) != "wrong or missing password" {
				t.Errorf("%s told a stranger %q", path, w.Body)
			}
		}
	}
}

func TestPageSaysItsVersionWithoutAPassword(t *testing.T) {
	f, dir := pageRepo(t)
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	h := server.Handler(context.Background(), f, "main", "a long enough password")
	if w := get(h, "/health"); w.Code != 200 {
		t.Errorf("health: %d %s", w.Code, w.Body)
	}
	if w := get(h, "/version"); w.Code == 401 {
		t.Error("the version needs a password")
	}
	for _, path := range []string{"/", "/status.json", "/version/", "/health/../status.json", "//version"} {
		if w := get(h, path); w.Code == 200 {
			t.Errorf("%s got in without a password", path)
		}
	}
	// What went wrong can name things that are private.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	h = server.Handler(context.Background(), f, "main", "a long enough password")
	if w := get(h, "/health"); w.Code != 503 || strings.TrimSpace(w.Body.String()) != "can't read the repository" {
		t.Errorf("sick: %d %s", w.Code, w.Body)
	}
}
