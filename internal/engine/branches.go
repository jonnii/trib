package engine

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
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
	State    string `json:"state"`
	Commits  int    `json:"commits"`            // how many it would land, if it isn't squashed
	OnSource string `json:"onSource,omitempty"` // git or the adapter that supplied On
	On       string `json:"on,omitempty"`       // the branch it is stacked on, if that hasn't landed either
	Pull     *Pull  `json:"pull,omitempty"`
	Hotfix   string `json:"hotfix,omitempty"` // the stage that it is a hotfix for, if trib hotfix made it
	Makers
	Extent
}

// Extent is how much a piece of work changes and what is known about that. It leaves out
// what only the work below it changes.
type Extent struct {
	// Folders are the ones that it changes files in, at most two levels down, such as
	// internal/server, and "." for files at the top of the repository.
	Folders []string `json:"folders,omitempty"`
	Lines   int      `json:"lines,omitempty"` // added and taken out, commit by commit
	// Passed has the checks it needs to land that passed for its newest files. That counts
	// what is below it, but not what landed since it was begun.
	Passed []string `json:"passed,omitempty"`
	// Evidence maps each matching check to the commit that recorded it.
	// Unproven lists the remaining first-stage checks when we examined the tip.
	Evidence map[string]string `json:"evidence,omitempty"`
	Unproven []string          `json:"unproven,omitempty"`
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
	of                   string // the branch it was on, if that went on since
	time                 time.Time
	author, email, title string
	notice               *announcement
}

// tips lists the branches with something that head doesn't have, oldest first.
func (r Repo) tips(head string) ([]tip, error) {
	out, err := r.git("for-each-ref", "--no-merged="+head, "--sort=refname", "--sort=committerdate",
		"--format=%(objectname)%00%(refname)%00%(committerdate:iso-strict)%00%(authorname)%00%(authoremail:trim)%00%(contents:subject)", protocol.Branches)
	if err != nil {
		return nil, err
	}
	var found []tip
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 6)
		if len(f) != 6 {
			return nil, fmt.Errorf("unexpected output from git for-each-ref: %q", line)
		}
		if strings.HasPrefix(f[1], protocol.Branches+protocol.RequestBranches) || strings.HasPrefix(f[1], protocol.Branches+protocol.AnnouncementBranches) {
			continue
		}
		when, err := time.Parse(time.RFC3339, f[2])
		if err != nil {
			return nil, err
		}
		found = append(found, tip{sha: f[0], branch: strings.TrimPrefix(f[1], protocol.Branches), time: when,
			author: f[3], email: f[4], title: f[5]})
	}
	return found, nil
}

// pendingBranches lists the work that isn't on head and wasn't handed over, newest first. It
// leaves out branches that were given up or look forgotten. Those that keep says yes to
// are active however old they are, unless it is nil.
func (u *unlanded) pendingBranches(keep func(branch string) bool) []Branch {
	tips := slices.Clone(u.branchTips)
	slices.SortStableFunc(tips, func(a, b tip) int { return cmp.Or(b.time.Compare(a.time), cmp.Compare(a.branch, b.branch)) })
	var found []Branch
	for _, tip := range tips {
		if len(found) == showBranches {
			break
		}
		name, state := tip.branch, branchState(tip.time)
		if tip.of != "" || isHotfixBranch(name) {
			continue
		}
		if keep != nil && keep(name) {
			state = "active"
		} else if time.Since(tip.time) > staleBranch {
			continue
		}
		if u.asks[tip.sha] != "" || u.commits[tip.sha].drops != "" || slices.ContainsFunc(found, func(b Branch) bool { return b.SHA == tip.sha }) {
			continue
		}
		b := Branch{SHA: tip.sha, Name: name, Time: tip.time, Author: tip.author, Title: tip.title, State: state}
		if a := tip.notice; a != nil && a.title != "" {
			b.Title, b.Started, b.Makers, b.Hotfix = a.title, &a.began, a.by, a.hotfix
		}
		found = append(found, b)
	}
	for i := range found {
		b := &found[i]
		own := u.own(b.SHA, "")
		for _, c := range own {
			if !c.says() {
				b.Commits++
			}
			// Others may build on a hotfix that has landed, or merge it.
			if b.Hotfix == "" && c.mends != "" && !u.reach(u.tips[hotfixBranch(c.mends)])[c.sha] {
				b.Hotfix = c.mends
			}
		}
		if last, began := announced(own, b.Name); last != nil && b.Started == nil {
			b.Title, b.Started = last.title, &began
		}
	}
	return found
}

// folderOf returns the folder of a file, or the one two levels down that it is in. Many
// repositories have most of their code in one folder at the top, which says little.
func folderOf(file string) string {
	parts := strings.Split(path.Dir(file), "/")
	return strings.Join(parts[:min(len(parts), 2)], "/")
}

// extents fills in the extent of the work in a queue. Checks are those of the first stage.
func (t *Trib) extents(head string, config *Config, q *Queue) error {
	u := q.unlanded
	if len(u.work) == 0 {
		return nil
	}
	out, err := t.repo.log(head, slices.Sorted(maps.Values(u.tips)), "-z", "--numstat",
		"--format=%x01%H%x02%(trailers:key="+trailerName+",separator=%x0A)%x02")
	if err != nil {
		return err
	}
	type change struct {
		folders []string
		lines   int
		proves  []evidence
	}
	changes := map[string]change{}
	for entry := range strings.SplitSeq(out, "\x01") {
		f := strings.SplitN(entry, "\x02", 3)
		if len(f) != 3 {
			continue
		}
		c := change{proves: parseTrailers(f[1])}
		// Each file has the lines added, those taken out, and its name. If it was renamed,
		// the name is empty, and the old and the new one follow.
		files := strings.Split(strings.TrimLeft(f[2], "\x00\n"), "\x00")
		for i := 0; i < len(files); i++ {
			n := strings.SplitN(files[i], "\t", 3)
			if len(n) != 3 {
				continue
			}
			file := n[2]
			if file == "" && i+2 < len(files) {
				i += 2
				file = files[i]
			}
			added, _ := strconv.Atoi(n[0]) // it is "-" if the file isn't text
			cut, _ := strconv.Atoi(n[1])
			c.lines += added + cut
			c.folders = append(c.folders, folderOf(file))
		}
		changes[f[0]] = c
	}
	landed, _, err := t.evidence(head)
	if err != nil {
		return err
	}
	of := func(tip, on string) (e Extent, err error) {
		var below map[string]bool
		if on != "" {
			below = u.reach(u.tips[on])
		}
		found := map[EvidenceKey]string{}
		for commit := range u.orderedWork(tip, nil) {
			c := changes[commit.sha]
			// A branch inherits evidence from below. Prefer the first recording
			// in topological order when the same evidence appears more than once.
			for _, p := range c.proves {
				if found[p.key] == "" {
					found[p.key] = commit.sha
				}
			}
			if !below[commit.sha] {
				e.Folders = append(e.Folders, c.folders...)
				e.Lines += c.lines
			}
		}
		slices.Sort(e.Folders)
		e.Folders = slices.Compact(e.Folders)
		if len(e.Folders) == 0 {
			return e, nil
		}
		if len(found) == 0 && len(landed) == 0 {
			e.Unproven = config.Stages[0].Checks
			return e, nil
		}
		for key, sha := range landed {
			if found[key] == "" {
				found[key] = sha
			}
		}
		checks, err := t.planChecks(config, config.Stages[0], tip, found)
		for _, c := range checks {
			if c.evidence != "" {
				e.Passed = append(e.Passed, c.name)
				if e.Evidence == nil {
					e.Evidence = map[string]string{}
				}
				e.Evidence[c.name] = c.evidence
			} else {
				e.Unproven = append(e.Unproven, c.name)
			}
		}
		return e, err
	}
	for i := range q.Branches {
		b := &q.Branches[i]
		if b.Extent, err = of(b.SHA, b.On); err != nil {
			return err
		}
	}
	for i := range q.Requests {
		r := &q.Requests[i]
		if r.Extent, err = of(r.SHA, r.On); err != nil {
			return err
		}
	}
	return nil
}

// on returns the unlanded branch that another builds on. What a project's own tool
// says about a branch counts for more than its commits.
func (u *unlanded) on(branch string, s *Stacks) (string, string) {
	if on := u.nearest(branch, false); on != "" && u.of[on] == u.branchOf(branch) {
		return on, "git" // no tool knows about that
	}
	if s != nil {
		if on, ok := s.On[u.branchOf(branch)]; ok {
			if _, ok := u.tips[on]; !ok {
				return "", ""
			}
			return on, s.From
		}
	}
	if on := u.nearest(branch, false); on != "" {
		return on, "git"
	}
	return "", ""
}

// nearest finds the closest branch by ancestry, optionally only among submissions.
func (u *unlanded) nearest(branch string, submitted bool) string {
	names := map[string]string{} // of the other branches, by their newest commit
	own := u.branchOf(branch)
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(u.tips)), func(name string) bool {
		if submitted && u.passed[name] && u.of[name] == own {
			return true
		}
		// A hotfix goes into the main branch by itself, or whatever has it takes its place.
		return name == branch || isHotfixBranch(name) || u.tips[name] == u.tips[branch] || submitted && u.asks[u.tips[name]] == ""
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
