package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Branch is work that nobody has handed over yet.
type Branch struct {
	Name    string    `json:"name"`
	SHA     string    `json:"sha"`
	Title   string    `json:"title"` // of its newest commit
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
	Commits int       `json:"commits"`      // how many it would land, if it isn't squashed
	On      string    `json:"on,omitempty"` // the branch it is stacked on, if that hasn't landed either
}

const (
	// showBranches is the most branches a snapshot has.
	showBranches = 20
	// staleBranch is when a branch that nobody touches stops being work in progress.
	staleBranch = 14 * 24 * time.Hour
)

// branches lists the work that isn't on head and wasn't handed over, newest first. It
// leaves out branches that look forgotten.
func (r Repo) branches(head string, requests []Request) ([]Branch, error) {
	out, err := r.git("for-each-ref", "--no-merged="+head, "--sort=refname", "--sort=-committerdate",
		"--format=%(objectname)%00%(refname)%00%(committerdate:iso-strict)%00%(authorname)%00"+
			"%(contents:trailers:key="+requestTrailer+",valueonly,separator=%x2C)%00%(contents:subject)", branchRefs)
	if err != nil {
		return nil, err
	}
	var found []Branch
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 6)
		if len(f) != 6 {
			return nil, fmt.Errorf("unexpected output from git for-each-ref: %q", line)
		}
		when, err := time.Parse(time.RFC3339, f[2])
		if err != nil {
			return nil, err
		}
		if time.Since(when) > staleBranch || len(found) == showBranches {
			break
		}
		if f[4] != "" || slices.ContainsFunc(found, func(b Branch) bool { return b.SHA == f[0] }) {
			continue
		}
		found = append(found, Branch{SHA: f[0], Name: strings.TrimPrefix(f[1], branchRefs), Time: when, Author: f[3], Title: f[5]})
	}
	if len(found) == 0 {
		return nil, nil
	}
	return found, r.stack(head, found, requests)
}

// stack finds out how much is on each branch, and which of the others it builds on.
func (r Repo) stack(head string, found []Branch, requests []Request) error {
	args := []string{"rev-list", "--parents", "^" + head}
	for _, b := range found {
		args = append(args, b.SHA)
	}
	out, err := r.git(args...)
	if err != nil {
		return err
	}
	parents := map[string][]string{} // of each commit that head doesn't have
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		parents[f[0]] = f[1:]
	}
	names := map[string]string{} // of the branches, by their newest commit
	for _, b := range found {
		names[b.SHA] = b.Name
	}
	for _, q := range requests {
		// What was handed over ends in an empty commit that other work rarely has.
		names[q.SHA] = q.Branch
		if work, err := r.commit(q.SHA + "^"); err == nil {
			names[work] = q.Branch
		}
	}
	for i := range found {
		b := &found[i]
		// The first branch on the way down is the nearest.
		seen, next := map[string]bool{b.SHA: true}, []string{b.SHA}
		for len(next) > 0 {
			commit := next[0]
			next = next[1:]
			if b.On == "" && names[commit] != b.Name {
				b.On = names[commit]
			}
			for _, p := range parents[commit] {
				if _, ok := parents[p]; ok && !seen[p] {
					seen[p] = true
					next = append(next, p)
				}
			}
		}
		b.Commits = len(seen)
	}
	return nil
}
