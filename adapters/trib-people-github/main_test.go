package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

func testKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func TestSignIn(t *testing.T) {
	a := app{Site: github.At("github.example.com"), id: "Iv1", secret: "s", key: testKey(t)}
	q := adapter.SignInRequest{Back: "https://trib.example.com/signed-in", State: "a b", Challenge: "c"}
	said, err := a.signIn(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(said.URL)
	if v := u.Query(); err != nil || u.Host != "github.example.com" || v.Get("client_id") != "Iv1" || v.Get("redirect_uri") != q.Back || v.Get("state") != "a b" || v.Get("code_challenge") != "c" || v.Get("code_challenge_method") != "S256" || strings.Contains(said.URL, "secret") {
		t.Errorf("got %s", said.URL)
	}
	for _, bad := range []app{{}, {wrong: errors.New("no host"), id: "Iv1", secret: "s", key: a.key}, {id: "Iv1", secret: "s"}, {id: "Iv1", secret: "s", key: "no key"}, {secret: "s", key: a.key}} {
		if _, err := bad.signIn(context.Background(), q); err == nil {
			t.Errorf("starts without all settings: %+v", bad)
		}
	}
}

func TestWhoAndWhatTheyCanDo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("code") != "right" || r.FormValue("client_secret") != "s" || r.FormValue("code_verifier") != "v" || r.Header.Get("Accept") != "application/json" {
			fmt.Fprint(w, `{"error": "bad_verification_code", "error_description": "The code is incorrect."}`)
			return
		}
		fmt.Fprint(w, `{"access_token": "ghu_x"}`)
	})
	only := func(token, answer string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); given != token && (token != "app" || strings.Count(given, ".") != 2) {
				http.Error(w, "{}", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, answer)
		}
	}
	mux.Handle("GET /user", only("ghu_x", `{"id": 7, "login": "ann"}`))
	mux.Handle("GET /repos/o/open/installation", only("app", `{"id": 1}`))
	mux.Handle("GET /repos/o/closed/installation", only("app", `{"id": 1}`))
	mux.Handle("POST /app/installations/1/access_tokens", only("app", `{"token": "ghs_x"}`))
	mux.Handle("GET /repos/o/open", only("ghs_x", `{"private": false}`))
	mux.Handle("GET /repos/o/closed", only("ghs_x", `{"private": true}`))
	for name, is := range map[string]string{"ann": `"write", "user": {"id": 7}`, "root": `"admin", "user": {"id": 8}`, "guest": `"read", "user": {"id": 9}`, "gone": `"none", "user": {"id": 10}`} {
		mux.Handle("GET /repos/o/open/collaborators/"+name+"/permission", only("ghs_x", `{"permission": `+is+`}`))
		mux.Handle("GET /repos/o/closed/collaborators/"+name+"/permission", only("ghs_x", `{"permission": `+is+`}`))
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	a, ctx := app{Web: srv.URL, API: srv.URL, id: "Iv1", secret: "s", key: testKey(t)}, context.Background()

	if who, err := a.signedIn(ctx, adapter.SignedInRequest{Query: map[string]string{"code": "right"}, Verifier: "v"}); err != nil || who.ID != "7" || who.Name != "ann" {
		t.Error(who, err)
	}
	for _, q := range []adapter.SignedInRequest{
		{Query: map[string]string{"code": "wrong"}, Verifier: "v"},
		{Query: map[string]string{"code": "right"}, Verifier: "other"},
		{Query: map[string]string{"error": "access_denied"}, Verifier: "v"},
		{Verifier: "v"},
	} {
		if who, err := a.signedIn(ctx, q); err == nil {
			t.Errorf("%+v signs %s in", q, who.Name)
		}
	}

	for _, tt := range []struct{ repo, id, name, can string }{
		{"open", "7", "ann", adapter.CanPush}, {"open", "8", "root", adapter.CanPush}, {"open", "9", "guest", adapter.CanRead},
		{"open", "10", "gone", adapter.CanNothing}, {"open", "11", "nobody", adapter.CanNothing},
		{"open", "6", "ann", adapter.CanNothing}, // someone else has the name now
		{"closed", "9", "guest", adapter.CanRead},
	} {
		got, err := a.may(ctx, "/repos/o/"+tt.repo, tt.id, tt.name)
		if err != nil || got.Can != tt.can || got.Public == nil || *got.Public != (tt.repo == "open") {
			t.Errorf("%+v: %+v, %v", tt, got, err)
		}
	}
	if _, err := a.may(ctx, "/repos/o/other", "7", "ann"); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("without the app: %v", err)
	}
}

func TestTheRepositoryIsWherePeopleSignIn(t *testing.T) {
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := app{Site: github.At("github.example.com"), id: "Iv1", secret: "s", key: testKey(t)}
	t.Setenv("GH_REPO", "github.com/o/r")
	if _, err := a.person(context.Background(), adapter.PersonRequest{ID: "7", Name: "ann"}); err == nil || !strings.Contains(err.Error(), github.HostVariable) {
		t.Errorf("another GitHub: %v", err)
	}
	// An account with that number can be somebody else there, so nothing may be asked.
	a.API = srv.URL
	if _, err := a.person(context.Background(), adapter.PersonRequest{ID: "7", Name: "ann"}); err == nil || asked != "" {
		t.Errorf("asked for %q, %v", asked, err)
	}
}
