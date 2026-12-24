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
	"github.com/jonnii/trib/adapters/internal/github"
)

// fake does what GitHub did on 2026-12-24: it refuses to change the base of a pull request in
// a stack, and only makes a stack of a chain.
type fake struct {
	base   map[int]string
	state  map[int]string
	stack  []int  // the only one
	refuse string // a request that fails once
}

func sha(n int) string { return strings.Repeat(fmt.Sprint(n), 40) }

func (f *fake) pull(n int) map[string]any {
	repo := map[string]any{"full_name": "o/r"}
	p := map[string]any{"number": n, "state": f.state[n], "html_url": fmt.Sprint("u", n),
		"head": map[string]any{"ref": fmt.Sprint("b", n), "sha": sha(n), "repo": repo}, "base": map[string]any{"ref": f.base[n], "repo": repo}}
	if f.state[n] == "merged" {
		p["state"], p["merged_at"] = "closed", "2026-12-24T14:00:00Z"
	}
	for _, s := range f.stack {
		if s == n {
			p["stack"] = map[string]any{"number": 9}
		}
	}
	return p
}

func (f *fake) serve(t *testing.T) github.Repo {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		what := r.Method + " " + r.URL.Path
		fail := func(why string) {
			w.WriteHeader(422)
			fmt.Fprintf(w, `{"message": "Validation Failed", "errors": [{"message": %q}]}`, why)
		}
		if r.ContentLength > 0 && r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(415)
			return
		}
		if what == f.refuse {
			f.refuse = ""
			fail("not now")
			return
		}
		var sent struct {
			Base  string
			Pulls []int `json:"pull_requests"`
		}
		json.NewDecoder(r.Body).Decode(&sent)
		var n int
		switch {
		case what == "GET /pulls":
			var all []any
			for n := 3; n > 0; n-- {
				if (f.state[n] == "open") == (r.URL.Query().Get("state") == "open") {
					all = append(all, f.pull(n))
				}
			}
			json.NewEncoder(w).Encode(all)
		case what == "POST /stacks/9/unstack":
			f.stack = nil
			w.WriteHeader(204)
		case what == "POST /stacks":
			for i, n := range sent.Pulls {
				if i > 0 && f.base[n] != fmt.Sprint("b", sent.Pulls[i-1]) {
					fail("not a chain")
					return
				}
			}
			f.stack = sent.Pulls
			w.WriteHeader(201)
			fmt.Fprint(w, `{"number": 9}`)
		default:
			if _, err := fmt.Sscanf(r.URL.Path, "/pulls/%d", &n); err != nil {
				t.Errorf("unexpected %s", what)
			}
			if r.Method == http.MethodPatch {
				if f.pull(n)["stack"] != nil {
					fail("Cannot change the base branch because the pull request is part of a stack.")
					return
				}
				f.base[n] = sent.Base
			}
			json.NewEncoder(w).Encode(f.pull(n))
		}
	}))
	t.Cleanup(srv.Close)
	return github.Repo{API: srv.URL}
}

func newFake(stack ...int) *fake {
	return &fake{base: map[int]string{1: "main", 2: "b1", 3: "b2"}, state: map[int]string{1: "open", 2: "open", 3: "open"}, stack: stack}
}

func TestLanding(t *testing.T) {
	ctx := context.Background()
	chain, flat := map[int]string{1: "main", 2: "b1", 3: "b2"}, map[int]string{1: "main", 2: "main", 3: "main"}
	for _, stack := range [][]int{{1, 2, 3}, nil} { // and a chain made by hand
		f := newFake(stack...)
		repo := f.serve(t)
		p, err := plan(ctx, repo, "main", "b3")
		if err != nil || len(p.Members) != 3 || p.Combines || (p.Keep == inStack) != (stack != nil) ||
			p.Members[2] != (adapter.StackMember{Branch: "b3", Commit: sha(3), Into: "b2", Number: 3, URL: "u3"}) {
			t.Fatalf("%+v, %v", p, err)
		}
		if !reflect.DeepEqual(f.base, chain) {
			t.Fatal("looking changed something")
		}
		f.refuse = "PATCH /pulls/3"
		if err := flatten(ctx, repo, "main", p); err == nil || !strings.Contains(err.Error(), "not now") {
			t.Fatal(err)
		}
		if err := flatten(ctx, repo, "main", p); err != nil || !reflect.DeepEqual(f.base, flat) {
			t.Fatalf("going on: %v, %v", err, f.base)
		}
		for range 2 {
			if a, err := finishWith(ctx, repo, adapter.FinishRequest{Plan: p}); err != nil || !a.Done || !reflect.DeepEqual(f.base, chain) || !reflect.DeepEqual(f.stack, stack) {
				t.Fatalf("putting it back: %v, %v, %v", err, f.base, f.stack)
			}
		}
		if err := flatten(ctx, repo, "main", p); err != nil {
			t.Fatal(err)
		}
		f.state = map[int]string{1: "merged", 2: "merged", 3: "merged"}
		if a, err := finishWith(ctx, repo, adapter.FinishRequest{Plan: p, Landed: true}); err != nil || !a.Done || a.Why != "" {
			t.Errorf("%+v, %v", a, err)
		}
	}
}

func TestPlan(t *testing.T) {
	ctx := context.Background()
	f := newFake(1, 2, 3)
	repo := f.serve(t)
	if _, err := plan(ctx, repo, "main", "b2"); err == nil || !strings.Contains(err.Error(), "left behind") {
		t.Errorf("from the middle: %v", err)
	}
	f.state[1] = "merged"
	if p, err := plan(ctx, repo, "main", "b3"); err != nil || len(p.Members) != 2 || p.Members[0].Number != 2 {
		t.Errorf("above what landed: %+v, %v", p, err)
	}
	f.state[1] = "closed"
	if _, err := plan(ctx, repo, "main", "b3"); err == nil || !strings.Contains(err.Error(), "b1 is below this") {
		t.Errorf("above what was given up: %v", err)
	}
	if _, err := plan(ctx, repo, "main", "other"); err == nil || !strings.Contains(err.Error(), "no open pull request") {
		t.Errorf("without one: %v", err)
	}
}
