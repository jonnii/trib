package engine

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Branch is work that nobody has handed over yet.
type Branch struct {
	Name   string    `json:"name"`
	SHA    string    `json:"sha"`
	Title  string    `json:"title"` // what it was announced as, or else its newest commit
	Author string    `json:"author"`
	Time   time.Time `json:"time"` // of its newest commit
	// Started is when it was announced, if it was.
	Started *time.Time `json:"started,omitempty"`
	// State is active, quiet or dormant, depending on how long ago its newest commit is.
	State   string `json:"state"`
	Commits int    `json:"commits"`      // how many it would land, if it isn't squashed
	On      string `json:"on,omitempty"` // the branch it is stacked on, if that hasn't landed either
	Pull    *Pull  `json:"pull,omitempty"`
	// Folders are the ones at the top of the repository that it changes files in, and "."
	// for files outside of any.
	Folders []string `json:"folders,omitempty"`
}

const (
	// showBranches is the most branches a snapshot has. More than that can't be told
	// apart on the page.
	showBranches = 500
	// quietBranch is when it becomes worth saying that nothing has happened for a while.
	quietBranch = 2 * time.Hour
	// dormantBranch is when a branch stops getting a line of its own.
	dormantBranch = 24 * time.Hour
	// staleBranch is when a branch that nobody touches stops being work in progress.
	staleBranch = 14 * 24 * time.Hour
)

func branchState(newest time.Time) string {
	switch age := time.Since(newest); {
	case age < quietBranch:
		return "active"
	case age < dormantBranch:
		return "quiet"
	default:
		return "dormant"
	}
}

// tip is the newest commit of a branch on the remote.
type tip struct {
	sha, branch          string
	time                 time.Time
	author, email, title string
	lands                string // the branch it asks to land on, if it hands work over
}

// tips lists the branches with something that head doesn't have, oldest first.
func (r Repo) tips(head string) ([]tip, error) {
	out, err := r.git("for-each-ref", "--no-merged="+head, "--sort=refname", "--sort=committerdate",
		"--format=%(objectname)%00%(refname)%00%(committerdate:iso-strict)%00%(authorname)%00%(authoremail:trim)%00"+
			"%(contents:trailers:key="+requestTrailer+",valueonly,separator=%x2C)%00%(contents:subject)", branchRefs)
	if err != nil {
		return nil, err
	}
	var found []tip
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 7)
		if len(f) != 7 {
			return nil, fmt.Errorf("unexpected output from git for-each-ref: %q", line)
		}
		if strings.HasPrefix(f[1], branchRefs+requestBranches) {
			continue
		}
		when, err := time.Parse(time.RFC3339, f[2])
		if err != nil {
			return nil, err
		}
		found = append(found, tip{sha: f[0], branch: strings.TrimPrefix(f[1], branchRefs), time: when,
			author: f[3], email: f[4], lands: f[5], title: f[6]})
	}
	return found, nil
}

// branches lists the work that isn't on head and wasn't handed over, newest first. It
// leaves out branches that were given up or look forgotten. Those that keep says yes to
// are active however old they are, unless it is nil.
func (r Repo) branches(u *unlanded, head string, keep func(branch string) bool) ([]Branch, error) {
	tips, err := r.tips(head)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(tips, func(a, b tip) int { return cmp.Or(b.time.Compare(a.time), cmp.Compare(a.branch, b.branch)) })
	var found []Branch
	for _, tip := range tips {
		if len(found) == showBranches {
			break
		}
		name, state := tip.branch, branchState(tip.time)
		if keep != nil && keep(name) {
			state = "active"
		} else if time.Since(tip.time) > staleBranch {
			continue
		}
		if u.asks[tip.sha] != "" || tip.lands != "" || u.commits[tip.sha].drops != "" || slices.ContainsFunc(found, func(b Branch) bool { return b.SHA == tip.sha }) {
			continue
		}
		found = append(found, Branch{SHA: tip.sha, Name: name, Time: tip.time, Author: tip.author, Title: tip.title, State: state})
	}
	for i := range found {
		b := &found[i]
		below := u.reach(b.SHA)
		var own []workCommit
		for _, c := range u.work {
			if below[c.sha] {
				own = append(own, c)
				if !c.says() {
					b.Commits++
				}
			}
		}
		if last, began := announced(own, b.Name); last != nil {
			b.Title, b.Started = last.title, &began
		}
	}
	return found, nil
}

// folders fills in what the work in a queue touches. Work that builds on other work
// doesn't touch what only that changes.
func (r Repo) folders(head string, q *Queue) error {
	u := q.unlanded
	if len(u.work) == 0 {
		return nil
	}
	out, err := r.log(head, slices.Sorted(maps.Values(u.tips)), "--name-only", "--format=%x00%H")
	if err != nil {
		return err
	}
	touched := map[string][]string{} // by commit
	for entry := range strings.SplitSeq(out, "\x00") {
		commit, files, _ := strings.Cut(entry, "\n")
		for file := range strings.Lines(files) {
			file = strings.TrimSuffix(file, "\n")
			if name, err := strconv.Unquote(file); err == nil {
				file = name // git quotes unusual ones
			}
			if file == "" {
				continue
			}
			folder, _, inside := strings.Cut(file, "/")
			if !inside {
				folder = "."
			}
			touched[commit] = append(touched[commit], folder)
		}
	}
	of := func(tip, on string) []string {
		var below map[string]bool
		if on != "" {
			below = u.reach(u.tips[on])
		}
		var found []string
		for commit := range u.reach(tip) {
			if !below[commit] {
				found = append(found, touched[commit]...)
			}
		}
		slices.Sort(found)
		return slices.Compact(found)
	}
	for i := range q.Branches {
		q.Branches[i].Folders = of(q.Branches[i].SHA, q.Branches[i].On)
	}
	for i := range q.Requests {
		q.Requests[i].Folders = of(q.Requests[i].SHA, q.Requests[i].On)
	}
	return nil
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
	return u.nearest(branch, false)
}

// nearest finds the closest branch by ancestry, optionally only among submissions.
func (u *unlanded) nearest(branch string, submitted bool) string {
	names := map[string]string{} // of the other branches, by their newest commit
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(u.tips)), func(name string) bool {
		return name == branch || u.tips[name] == u.tips[branch] || submitted && u.asks[u.tips[name]] == ""
	})
	for _, name := range others {
		if done := u.finished(name); done != u.finished(branch) { // or neither builds on the other
			names[done] = name
		}
	}
	for _, name := range others {
		names[u.tips[name]] = name // even if another has nothing of its own on top of it yet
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
