package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/jonnii/trib/adapter"
)

// executable is Stackit itself, which has to be 0.32 or newer.
var executable = "stackit"

type revision struct {
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
}

// result is the part of Stackit's answers that matters here.
type result struct {
	Version       int    `json:"version"`
	State         string `json:"state"`
	Repository    string `json:"repository"`
	Consolidation struct {
		revision
		PR  int    `json:"pr"`
		URL string `json:"url"`
	} `json:"consolidation"`
	Members []struct {
		revision
		PR   int    `json:"pr"`
		Base string `json:"base"`
	} `json:"members"`
	Base     revision `json:"base"`
	Message  string   `json:"message"`
	Warnings []string `json:"warnings"`
}

// prepare has Stackit make one pull request with the whole stack.
func prepare(ctx context.Context, req adapter.PrepareRequest) (p adapter.StackPlan, err error) {
	if req.Number != 0 {
		return made(ctx, req)
	}
	want, how := "planned", "--dry-run"
	if req.Plan != nil {
		want, how = "prepared", "--yes"
	}
	r, err := stackit(ctx, want, "ship", "--prepare-only", "--branch", req.Branch, how)
	if err != nil {
		return p, err
	}
	if r.Base.Branch != req.Target {
		return p, fmt.Errorf("would land on %q with Stackit, not on %s", r.Base.Branch, req.Target)
	}
	p = adapter.StackPlan{Combines: true, Notes: r.Warnings}
	for _, m := range r.Members {
		p.Members = append(p.Members, adapter.StackMember{Branch: m.Branch, Commit: m.SHA, Into: m.Base, Number: m.PR, URL: fmt.Sprintf("https://%s/pull/%d", r.Repository, m.PR)})
	}
	if c := r.Consolidation; req.Plan != nil {
		p.Combined = &adapter.StackMember{Branch: c.Branch, Commit: c.SHA, Into: req.Target, Number: c.PR, URL: c.URL}
	}
	return p, nil
}

// record is what Stackit writes at the end of the commit that it makes. The order of the
// fields matters, because the name of the branch is a hash of this.
type record struct {
	Version    int      `json:"version"`
	Repository string   `json:"repository"`
	Base       revision `json:"base"`
	Members    []struct {
		revision
		PR   int    `json:"pr"`
		Base string `json:"base"`
	} `json:"members"`
}

// made reads back what is in a combined pull request. GitHub keeps its commit after it is
// closed, when the branch is gone.
func made(ctx context.Context, req adapter.PrepareRequest) (p adapter.StackPlan, err error) {
	name := fmt.Sprintf("refs/pull/%d/head", req.Number)
	line, err := git(ctx, "", "ls-remote", "--refs", req.Remote, name)
	if err != nil {
		return p, err
	}
	sha, got, _ := strings.Cut(strings.TrimSpace(line), "\t")
	if got != name {
		return p, fmt.Errorf("%s has no %s", req.Remote, name)
	}
	if _, err := git(ctx, "", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", req.Remote, name); err != nil {
		return p, err
	}
	msg, err := git(ctx, "", "show", "-s", "--format=%B", sha)
	if err != nil {
		return p, err
	}
	msg = strings.TrimSpace(msg)
	last := msg[strings.LastIndex(msg, "\n")+1:]
	data, ok := strings.CutPrefix(last, "Stackit-Preparation: ")
	var r record
	if !ok || json.Unmarshal([]byte(data), &r) != nil || r.Version != 1 {
		return p, fmt.Errorf("#%d wasn't made by Stackit, or by a version that this doesn't know", req.Number)
	}
	url := func(number int) string { return fmt.Sprintf("https://%s/pull/%d", r.Repository, number) }
	p.Combines = true
	for _, m := range r.Members {
		p.Members = append(p.Members, adapter.StackMember{Branch: m.Branch, Commit: m.SHA, Into: m.Base, Number: m.PR, URL: url(m.PR)})
	}
	into := r.Base.Branch
	r.Base.SHA = ""
	named, err := json.Marshal(r)
	p.Combined = &adapter.StackMember{Branch: fmt.Sprintf("stack-merge-external-%x", sha256.Sum256(named)), Commit: sha, Into: into, Number: req.Number, URL: url(req.Number)}
	return p, err
}

// finish has Stackit close what is left open and clean up, or give up the pull request.
func finish(ctx context.Context, req adapter.FinishRequest) (a adapter.FinishAnswer, err error) {
	c := req.Plan.Combined
	if c == nil {
		return a, errors.New("the plan has no combined pull request")
	}
	action, want := "finalize", "finalized"
	if !req.Landed {
		action, want = "abort", "aborted"
	}
	r, err := stackit(ctx, want, action, "--pr", fmt.Sprint(c.Number), "--head", c.Commit, "--yes")
	if err != nil {
		return a, err
	}
	if got := r.Consolidation; got.PR != c.Number || got.SHA != c.Commit || got.Branch != c.Branch {
		return a, errors.New("unexpected cleanup by Stackit of a different preparation")
	}
	return adapter.FinishAnswer{Done: true, Why: strings.Join(r.Warnings, "\n")}, nil
}

func stackit(ctx context.Context, want string, args ...string) (r result, err error) {
	cmd := exec.CommandContext(ctx, executable, append(append([]string{"merge"}, args...), "--no-interactive", "--json")...)
	var diag bytes.Buffer
	cmd.Stderr = &diag
	data, err := cmd.Output()
	parse := json.Unmarshal(data, &r)
	if err != nil {
		if r.Message != "" {
			return r, fmt.Errorf("stackit: %s", r.Message)
		}
		return r, fmt.Errorf("stackit merge %s (requires Stackit 0.32 or newer): %w %s", args[0], err, strings.TrimSpace(diag.String()))
	}
	if parse != nil || r.Version != 1 || r.State != want {
		return r, fmt.Errorf("expected a version 1 %s response from Stackit", want)
	}
	return r, nil
}
