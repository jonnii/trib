package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"

	"github.com/jonnii/trib/adapter"
)

const secret = "It's a Secret to Everybody"

func hook(event, body string) adapter.NewsRequest {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return adapter.NewsRequest{Body: []byte(body), Headers: map[string]string{
		"content-type": "application/json", "x-github-event": event, "x-hub-signature-256": fmt.Sprintf("sha256=%x", mac.Sum(nil))}}
}

func TestNews(t *testing.T) {
	for _, c := range []struct {
		event, body string
		want        []adapter.News
	}{
		{"push", `{"ref": "refs/heads/a/b"}`, []adapter.News{{Kind: "pushed", Branch: "a/b"}}},
		{"push", `{"ref": "refs/tags/v1"}`, nil},
		{"pull_request", `{"action": "opened", "pull_request": {"head": {"ref": "work"}}}`, []adapter.News{{Kind: "pull-changed", Branch: "work"}}},
		{"pull_request_review", `{"pull_request": {"head": {"ref": "work"}}}`, []adapter.News{{Kind: "pull-changed", Branch: "work"}}},
		{"issue_comment", `{"issue": {"pull_request": {}}}`, []adapter.News{{Kind: "pull-changed"}}},
		{"issue_comment", `{"issue": {}}`, nil},
		{"ping", `{"zen": "Design for failure."}`, nil},
	} {
		got, err := read(secret, hook(c.event, c.body))
		if err != nil || got.Refused || !reflect.DeepEqual(got.News, c.want) {
			t.Errorf("%s %s: got %+v, %v", c.event, c.body, got, err)
		}
	}
}

func TestNewsThatIsNotFromGitHub(t *testing.T) {
	good := hook("push", `{"ref": "refs/heads/main"}`)
	// From GitHub's documentation.
	known := adapter.NewsRequest{Body: []byte("Hello, World!"), Headers: map[string]string{
		"x-hub-signature-256": "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"}}
	if a, err := read(secret, known); a.Refused || err == nil {
		t.Errorf("GitHub's own example: %+v, %v", a, err) // it is signed, but isn't JSON
	}
	forged := good
	forged.Body = []byte(`{"ref": "refs/heads/other"}`)
	unsigned := adapter.NewsRequest{Body: good.Body, Headers: map[string]string{"x-github-event": "push"}}
	for name, req := range map[string]adapter.NewsRequest{"forged": forged, "unsigned": unsigned} {
		if a, err := read(secret, req); err != nil || !a.Refused {
			t.Errorf("%s: %+v, %v", name, a, err)
		}
	}
	if a, err := read("", good); err == nil {
		t.Errorf("took it without a secret: %+v", a)
	}
}
