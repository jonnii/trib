package host_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/host"
)

var connectorPasswords = []string{engine.PasswordVariable, engine.WorkPasswordVariable, engine.MetricsTokenVariable, engine.NewsTokenVariable}

const connectorSetting = adapter.PrivatePrefix + "TEST_CONNECTOR"

// connector stands in for an adapter. What it keeps is a secret, and where the repository is.
var connector = adapter.Connector{
	Connect: func(_ context.Context, q adapter.ConnectRequest) (adapter.ConnectAnswer, error) {
		for _, name := range connectorPasswords {
			if _, found := os.LookupEnv(name); found {
				return adapter.ConnectAnswer{}, errors.New("unexpected setting " + name)
			}
		}
		if os.Getenv(connectorSetting) != "available" {
			return adapter.ConnectAnswer{}, errors.New("missing connector setting")
		}
		return adapter.ConnectAnswer{Tool: "Forge", Action: "https://forge.example/new?state=" + q.State,
			Fields: map[string]string{"back": q.Back, "hook": q.Hook, "odd": `"><script>`}}, nil
	},
	Connected: func(_ context.Context, q adapter.ConnectedRequest) (adapter.ConnectedAnswer, error) {
		if q.Query["code"] == "" {
			return adapter.ConnectedAnswer{}, errors.New("there is no code")
		}
		kept, err := json.Marshal(q.Query["code"])
		return adapter.ConnectedAnswer{Name: "ann", Manage: "https://forge.example/apps/trib", Kept: kept}, err
	},
	Repositories: func(_ context.Context, q adapter.RepositoriesRequest) (a adapter.RepositoriesAnswer, err error) {
		var at string
		err = json.Unmarshal(q.Kept, &at)
		a.Repositories = []adapter.Repository{{Name: "ann/project", URL: at}}
		return a, err
	},
	Access: func(_ context.Context, q adapter.AccessRequest) (adapter.AccessAnswer, error) {
		return adapter.AccessAnswer{User: "robot", Password: "secret-login", Ends: time.Now().Add(time.Hour),
			PasswordFile: "TRIB_ADAPTER_FORGE_FILE", Env: map[string]string{"TRIB_ADAPTER_FORGE_SIGN": "s"}}, nil
	},
	Which: func(_ context.Context, q adapter.WhichRequest) (adapter.WhichAnswer, error) {
		return adapter.WhichAnswer{Refused: q.Headers["x-signature"] != "right", URL: string(q.Body)}, nil
	},
}

// private serves a repository only to who has the login.
func private(t *testing.T, dir string) (url string) {
	t.Helper()
	path, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(path)), "git-http-backend"),
		Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(dir), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=robot"}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "robot" || password != "secret-login" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cert := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", cert)
	t.Setenv("NO_PROXY", "127.0.0.1")
	return srv.URL + "/" + filepath.Base(dir)
}

func TestAConnectionGetsIntoAPrivateRepository(t *testing.T) {
	for _, name := range connectorPasswords {
		t.Setenv(name, "host only")
	}
	t.Setenv(connectorSetting, "available")
	dir, _ := project(t, "'true'")
	at := private(t, dir)
	h, srv := started(t)

	code, page := ask(t, "GET", srv.URL+"/connect?owner=team", password, "")
	state := regexp.MustCompile(`state=([A-Z2-7]+)`).FindStringSubmatch(page)
	hook := regexp.MustCompile(`/hooks/[a-z2-7]+`).FindString(page)
	if code != http.StatusOK || state == nil || hook == "" || strings.Contains(page, "<script>") {
		t.Fatal(code, page)
	}
	back := srv.URL + "/connected?code=" + url.QueryEscape(at) + "&state="
	http.DefaultClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer func() { http.DefaultClient.CheckRedirect = nil }()
	for _, tt := range []struct {
		state, password string
		want            int
	}{
		{"GUESSED", password, http.StatusBadRequest},
		{state[1], "", http.StatusUnauthorized},
		{state[1], password, http.StatusSeeOther},
		{state[1], password, http.StatusBadRequest}, // it only works once
	} {
		if code, said := ask(t, "GET", back+tt.state, tt.password, ""); code != tt.want {
			t.Fatalf("%+v: %d %s", tt, code, said)
		}
	}
	_, said := ask(t, "GET", srv.URL+"/connections.json", password, "")
	var all struct{ Connections []host.ConnectionStatus }
	if err := json.Unmarshal([]byte(said), &all); err != nil || len(all.Connections) != 1 || len(all.Connections[0].Repositories) != 1 || strings.Contains(said, "kept") {
		t.Fatal(err, said)
	}
	c := all.Connections[0]
	if "/hooks/"+c.ID != hook {
		t.Errorf("the tool sends to %s, but that is %s", hook, c.ID)
	}
	if err := h.Put(host.Project{Name: "one", URL: at, Connection: "other"}); err == nil {
		t.Error("a project has a connection that doesn't exist")
	}
	if err := h.Put(host.Project{Name: "one", URL: at, Connection: c.ID}); err != nil {
		t.Fatal(err)
	}
	work(t, h, srv.URL, "one")
	eventually(t, "it moves the tag there", func() bool {
		return exec.Command("git", "-C", dir, "rev-parse", "-q", "--verify", "refs/tags/confidence/fast").Run() == nil
	})
	login := filepath.Join(h.Dir, "logins", "one")
	if info, err := os.Stat(login); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the login: %v, %v", info, err)
	}

	// Whoever sends something has to sign it, and it only goes to that repository's page.
	send := func(signature, about string) int {
		req, _ := http.NewRequest("POST", srv.URL+hook, strings.NewReader(about))
		req.Header.Set("X-Signature", signature)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := send("wrong", at); code != http.StatusUnauthorized {
		t.Error("a wrong signature:", code)
	}
	if code := send("right", at+"-other"); code != http.StatusNoContent {
		t.Error("about another repository:", code)
	}
	// This project has no forge in trib.yaml, so its page can't read what is sent.
	if code := send("right", at); code == http.StatusNoContent || code == http.StatusUnauthorized {
		t.Error("it didn't reach the page:", code)
	}

	if code, _ := ask(t, "DELETE", srv.URL+"/connections/"+c.ID, password, ""); code != http.StatusConflict {
		t.Error("a connection went while a project uses it:", code)
	}
	if err := h.Drop("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(login); !os.IsNotExist(err) {
		t.Error("the login is still there:", err)
	}
	if code, said := ask(t, "DELETE", srv.URL+"/connections/"+c.ID, password, ""); code != http.StatusNoContent {
		t.Error(code, said)
	}
}
