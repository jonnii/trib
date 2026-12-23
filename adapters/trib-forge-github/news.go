package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/adapters/internal/github"
)

// secretVariable holds what GitHub signs its webhooks with.
const secretVariable = adapter.PrivatePrefix + "GITHUB_WEBHOOK_SECRET"

// shortestSecret rules out ones that could be guessed from a signature.
const shortestSecret = 20

// payload is the part of a webhook that says what it is about. See
// https://docs.github.com/en/webhooks/webhook-events-and-payloads.
type payload struct {
	Ref         string       // of a push
	PullRequest *github.Pull `json:"pull_request"`
	Issue       *struct {
		PullRequest *struct{} `json:"pull_request"` // there if it is one
	}
}

func news(_ context.Context, req adapter.NewsRequest) (adapter.NewsAnswer, error) {
	return read(os.Getenv(secretVariable), req)
}

// read says what a webhook is about, if it does come from GitHub.
func read(secret string, req adapter.NewsRequest) (a adapter.NewsAnswer, err error) {
	if len(secret) < shortestSecret {
		return a, fmt.Errorf("%s has to be set to at least %d characters", secretVariable, shortestSecret)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(req.Body)
	given, err := hex.DecodeString(strings.TrimPrefix(req.Headers["x-hub-signature-256"], "sha256="))
	if err != nil || !hmac.Equal(given, mac.Sum(nil)) {
		return adapter.NewsAnswer{Refused: true}, nil
	}
	if kind, _, _ := strings.Cut(req.Headers["content-type"], ";"); kind != "application/json" {
		return a, errors.New("the webhook's content type has to be application/json")
	}
	var p payload
	if err := json.Unmarshal(req.Body, &p); err != nil {
		return a, fmt.Errorf("reading the webhook: %w", err)
	}
	switch req.Headers["x-github-event"] {
	case "push":
		// trib moves tags itself.
		if branch, ok := strings.CutPrefix(p.Ref, "refs/heads/"); ok {
			a.News = append(a.News, adapter.News{Kind: adapter.Pushed, Branch: branch})
		}
	case "pull_request", "pull_request_review":
		if p.PullRequest != nil {
			a.News = append(a.News, adapter.News{Kind: adapter.PullChanged, Branch: p.PullRequest.Head.Ref})
		}
	case "issue_comment":
		if p.Issue != nil && p.Issue.PullRequest != nil {
			a.News = append(a.News, adapter.News{Kind: adapter.PullChanged})
		}
	}
	return a, nil
}
