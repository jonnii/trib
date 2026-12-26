package main

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

func TestConnect(t *testing.T) {
	for _, tt := range []struct {
		home, owner, action string
		hook                bool
		host                string
	}{
		{"https://trib.example.com", "", "https://github.example.com/settings/apps/new?state=s+1", true, "github.example.com"},
		{"https://trib.example.com", "a-team", "https://octo.ghe.com/organizations/a-team/settings/apps/new?state=s+1", true, "octo.ghe.com"},
		{"https://trib.example.com", "", "https://github.com/settings/apps/new?state=s+1", true, ""},
		{"https://trib.example.com", "a-team", "https://github.com/organizations/a-team/settings/apps/new?state=s+1", true, ""},
		{"http://127.0.0.1:7337", "", "https://github.com/settings/apps/new?state=s+1", false, ""},
		{"https://homelab:7337", "", "https://github.com/settings/apps/new?state=s+1", false, ""},
	} {
		t.Setenv(github.HostVariable, tt.host)
		a, err := (app{github.Host, github.At}).connect(context.Background(), adapter.ConnectRequest{Home: tt.home, Owner: tt.owner, Back: tt.home + "/connected", Hook: tt.home + "/hooks/x", State: "s 1"})
		if err != nil || a.Action != tt.action {
			t.Errorf("%s: %s, %v", tt.home, a.Action, err)
		}
		var manifest struct {
			Public   bool
			Redirect string                `json:"redirect_url"`
			Hook     *struct{ URL string } `json:"hook_attributes"`
			Events   []string              `json:"default_events"`
		}
		if err := json.Unmarshal([]byte(a.Fields["manifest"]), &manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.Public || manifest.Redirect != tt.home+"/connected" || (manifest.Hook != nil) != tt.hook || (len(manifest.Events) > 0) != tt.hook {
			t.Errorf("%s: %s", tt.home, a.Fields["manifest"])
		}
	}
	if _, err := (app{github.Host, github.At}).connect(context.Background(), adapter.ConnectRequest{Owner: "a/../b"}); err == nil {
		t.Error("an organization can have any name")
	}
}

func TestTheAppsLogin(t *testing.T) {
	for _, host := range []string{"github.com", "github.example.com"} {
		t.Run(host, func(t *testing.T) { testTheAppsLogin(t, host) })
	}
}

func testTheAppsLogin(t *testing.T, host string) {
	// on puts something that GitHub says on this host.
	on := func(s string) string { return strings.ReplaceAll(s, "github.com", host) }
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	text := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	// signed checks the token the way that GitHub does.
	signed := func(r *http.Request) bool {
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if len(parts) != 3 {
			return false
		}
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var c struct {
			Iat, Exp int64
			Iss      string
		}
		json.Unmarshal(claims, &c)
		now := time.Now().Unix()
		return rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], signature) == nil && c.Iss == "7" && c.Iat <= now && c.Exp > now && c.Exp-now <= 600
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app-manifests/abc/conversions", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": 7, "name": "trib x", "pem": text, "webhook_secret": "a secret", "html_url": on("https://github.com/apps/trib-x"), "owner": map[string]string{"login": "ann"}})
	})
	app7 := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !signed(r) {
				http.Error(w, "{}", http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /app/installations", app7(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"id": 1}, {"id": 2, "suspended_at": "2026-01-01T00:00:00Z"}]`)
	}))
	mux.HandleFunc("GET /repos/ann/project/installation", app7(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"id": 1}`) }))
	var asked string
	mux.HandleFunc("POST /app/installations/1/access_tokens", app7(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = string(body)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"token": "ghs_x", "expires_at": "2030-01-01T00:00:00Z"}`)
	}))
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghs_x" {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, on(`{"repositories": [{"full_name": "ann/project", "clone_url": "https://github.com/ann/project.git"}, {"full_name": "ann/old", "clone_url": "https://github.com/ann/old.git", "archived": true}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()
	at := func(name string) github.Site {
		if name != host {
			t.Errorf("the app's key goes to %s", name)
		}
		return github.Site{Host: name, Web: "https://" + name, API: srv.URL}
	}
	a := app{func() (github.Site, error) { return at(host), nil }, at}

	made, err := a.connected(ctx, adapter.ConnectedRequest{Query: map[string]string{"code": "abc"}})
	if err != nil || made.Name != "ann" || made.Manage != on("https://github.com/apps/trib-x/installations/new") {
		t.Fatal(made, err)
	}
	// The setting is only for new apps.
	a.site = func() (github.Site, error) { return github.At("other.example.com"), nil }
	some, err := a.repositories(ctx, adapter.RepositoriesRequest{Kept: made.Kept})
	if err != nil || len(some.Repositories) != 1 || some.Repositories[0].Name != "ann/project" {
		t.Error(some, err)
	}
	login, err := a.access(ctx, adapter.AccessRequest{Kept: made.Kept, URL: on("https://github.com/ann/project.git")})
	if err != nil || login.Password != "ghs_x" || login.Env["TRIB_ADAPTER_GITHUB_WEBHOOK_SECRET"] != "a secret" || !strings.Contains(asked, `"repositories":["project"]`) {
		t.Error(login, err, asked)
	}
	for _, url := range []string{on("https://github.com/ann/other.git"), "https://example.com/ann/project.git", on("git@github.com:ann/project.git"), on("https://github.com:8443/ann/project.git")} {
		if _, err := a.access(ctx, adapter.AccessRequest{Kept: made.Kept, URL: url}); err == nil {
			t.Errorf("it gets into %s", url)
		}
	}

	body := []byte(`{"repository": {"clone_url": "https://github.com/ann/project.git"}}`)
	mac := hmac.New(sha256.New, []byte("a secret"))
	mac.Write(body)
	right := map[string]string{"x-hub-signature-256": "sha256=" + hex.EncodeToString(mac.Sum(nil))}
	if w, err := which(ctx, adapter.WhichRequest{Kept: made.Kept, Headers: right, Body: body}); err != nil || w.URL != "https://github.com/ann/project.git" {
		t.Error(w, err)
	}
	if w, err := which(ctx, adapter.WhichRequest{Kept: made.Kept, Headers: right, Body: append(body, ' ')}); err != nil || !w.Refused {
		t.Error("it takes what GitHub didn't sign:", w, err)
	}
}
