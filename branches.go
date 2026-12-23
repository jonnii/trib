package main

import (
	"fmt"
	"maps"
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
	Pull    *Pull     `json:"pull,omitempty"`
}

const (
	// showBranches is the most branches a snapshot has.
	showBranches = 20
	// staleBranch is when a branch that nobody touches stops being work in progress.
	staleBranch = 14 * 24 * time.Hour
)

// branches lists the work that isn't on head and wasn't handed over, newest first. It
// leaves out branches that look forgotten and have no open pull request.
func (r Repo) branches(u *unlanded, head string, requests []Request, pulls *Pulls) ([]Branch, error) {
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
		if len(found) == showBranches {
			break
		}
		if time.Since(when) > staleBranch && !pulls.has(strings.TrimPrefix(f[1], branchRefs)) {
			continue
		}
		if f[4] != "" || slices.ContainsFunc(found, func(b Branch) bool { return b.SHA == f[0] }) {
			continue
		}
		found = append(found, Branch{SHA: f[0], Name: strings.TrimPrefix(f[1], branchRefs), Time: when, Author: f[3], Title: f[5]})
	}
	if len(found) == 0 {
		return nil, nil
	}
	for i := range found {
		found[i].Commits = len(u.reach(found[i].SHA))
	}
	return found, nil
}

// on returns the unlanded branch that another builds on. What a project's own tool
// says about a branch counts for more than its commits.
func (u *unlanded) on(branch string, s *Stacks) string {
	if s != nil {
		if on, ok := s.On[branch]; ok {
			if _, ok := u.tips[on]; !ok {
				return ""
			}
			return on
		}
	}
	names := map[string]string{} // of the other branches, by their newest commit
	for _, name := range slices.Sorted(maps.Keys(u.tips)) {
		if tip := u.tips[name]; name != branch && tip != u.tips[branch] {
			names[tip], names[u.finished(name)] = name, name
		}
	}
	// The first branch on the way down is the nearest.
	seen, next := map[string]bool{}, []string{u.tips[branch]}
	for len(next) > 0 {
		commit := next[0]
		next = next[1:]
		if name := names[commit]; name != "" {
			return name
		}
		for _, p := range u.parents[commit] {
			if _, ok := u.parents[p]; ok && !seen[p] {
				seen[p] = true
				next = append(next, p)
			}
		}
	}
	return ""
}
