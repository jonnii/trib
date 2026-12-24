// Command trib-stacks-stackit tells trib which branches build on which, from what
// stackit (https://github.com/getstackit/stackit) keeps in the repository. It needs
// neither stackit nor access to GitHub, because `stackit submit` pushes one ref for
// each branch.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/jonnii/trib/adapter"
)

const (
	remoteRefs = "refs/stackit/metadata/"
	// copyRefs keeps the remote's answers apart from the metadata of someone who
	// uses stackit in this clone, who may have changes to push.
	copyRefs = "refs/trib/stackit/metadata/"
)

// metadata is the part of a branch's metadata that matters here. stackit describes
// all of it in docs/metadata.md.
type metadata struct {
	Parent string `json:"parentBranchName"`
	Type   string `json:"branchType"`
	PR     struct {
		State string `json:"state"`
	} `json:"prInfo"`
}

func main() { adapter.StacksThatLand(stacks, prepare, finish) }

func stacks(ctx context.Context, req adapter.StacksRequest) (a adapter.StacksAnswer, err error) {
	if _, err := git(ctx, "", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--prune",
		req.Remote, "+"+remoteRefs+"*:"+copyRefs+"*"); err != nil {
		return a, err
	}
	known, err := read(ctx)
	if err != nil {
		return a, err
	}
	for _, name := range req.Branches {
		if on := parent(known, name); on != "" {
			a.Branches = append(a.Branches, adapter.StackedBranch{Name: name, On: on})
		}
	}
	return a, nil
}

// parent returns the branch that another builds on. It passes over those that are only
// there to hold a worktree, and those that have been merged.
func parent(known map[string]metadata, name string) string {
	seen := map[string]bool{name: true}
	on := known[name].Parent
	for on != "" && !seen[on] {
		seen[on] = true
		m, ok := known[on]
		if !ok || m.Parent == "" || m.Type != "worktree-anchor" && m.PR.State != "MERGED" {
			break
		}
		on = m.Parent
	}
	return on
}

// read returns the metadata of every branch.
func read(ctx context.Context) (map[string]metadata, error) {
	out, err := git(ctx, "", "for-each-ref", "--format=%(objectname) %(refname)", copyRefs)
	if err != nil {
		return nil, err
	}
	var ids strings.Builder
	var names []string
	for line := range strings.Lines(out) {
		id, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		ids.WriteString(id + "\n")
		names = append(names, strings.TrimPrefix(ref, copyRefs))
	}
	if out, err = git(ctx, ids.String(), "cat-file", "--batch"); err != nil {
		return nil, err
	}
	known := map[string]metadata{}
	r := bufio.NewReader(strings.NewReader(out))
	for _, name := range names {
		header, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		f := strings.Fields(header) // the id, the type and the size
		if len(f) != 3 {
			return nil, fmt.Errorf("unexpected output from git cat-file: %q", header)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, err
		}
		data := make([]byte, size+1) // and a newline
		if _, err := io.ReadFull(r, data); err != nil {
			return nil, err
		}
		var m metadata
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("the metadata of %s: %w", name, err)
		}
		known[name] = m
	}
	return known, nil
}

func git(ctx context.Context, input string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("git %s: %w\n%s", args[0], err, bytes.TrimSpace(exit.Stderr))
	}
	return string(out), err
}
