package engine

import (
	"slices"
	"strings"
)

// Whoever hands work over can go on with the same branch. What they handed over then
// counts as a branch of its own below theirs, so that all that trib does for a stack goes
// for it as well: it lands first, and what comes after it waits for that.
//
// That only goes for commits on top. If the branch no longer has the commits, somebody
// changed them or gave them up, and that takes them back, as does trib drop.

// goesOn is what a worker says that leaves work in line while its branch goes on.
const goesOn = "branches-go-on"

// earlierName names what was handed over before a branch went on.
func earlierName(branch, commit string) string { return branch + "@" + short(commit) }

// earlierOf returns the branch in such a name, or nothing if it isn't one.
func earlierOf(name string) string {
	if i := strings.LastIndex(name, "@"); i > 0 {
		return name[:i]
	}
	return ""
}

func (scan *queueScan) includeEarlier(r Repo, target, head string, markers []marker) error {
	now := map[string]tip{}
	for _, t := range scan.tips {
		now[t.branch] = t
	}
	var earlier []tip
	for _, m := range markers {
		on, ok := now[m.branch]
		// A stack that lands at once is approved as it is, so nothing may come on top.
		if !ok || m.branch == target || on.sha == m.head || m.stack != nil ||
			slices.ContainsFunc(earlier, func(t tip) bool { return t.of == m.branch && t.sha == m.head }) {
			continue
		}
		if err := scan.readWork(r, target, head); err != nil {
			return err
		}
		if keeps, err := scan.wentOn(r, m.branch, m.head, on.sha); err != nil {
			return err
		} else if keeps {
			earlier = append(earlier, tip{sha: m.head, branch: earlierName(m.branch, m.head), of: m.branch,
				time: m.when, author: on.author, email: on.email, title: m.title})
		}
	}
	scan.tips = append(earlier, scan.tips...)
	return nil
}

// Only unlanded commits are in the scan. On a linear path we can also
// check drops as we go. Across a merge Git must check the exact range,
// including any drops on a side already reachable from the target.
func (scan *queueScan) wentOn(r Repo, branch, handed, tip string) (bool, error) {
	want, ok := scan.commits[handed]
	if !ok {
		return false, nil
	}
	var seen map[string]bool
	next := []string{tip}
	for len(next) > 0 {
		sha := next[len(next)-1]
		next = next[:len(next)-1]
		if sha == handed {
			if seen != nil {
				return r.keptSince(branch, handed, tip)
			}
			return true, nil
		}
		c, ok := scan.commits[sha]
		if !ok || c.at >= want.at || seen[sha] {
			continue
		} // parents come later
		if seen == nil {
			if c.drops == branch {
				return false, nil
			}
			if len(c.parents) > 1 {
				seen = map[string]bool{}
			}
		}
		if seen != nil {
			seen[sha] = true
		}
		next = append(next, c.parents...)
	}
	return false, nil
}

// wentOn says whether a branch only got more commits since it was handed over, and none of
// them gives it up. Work that has landed doesn't count.
func (r Repo) wentOn(branch, handed, tip, target string) (bool, error) {
	if on, err := r.contains(tip, handed); err != nil || !on {
		return false, err
	}
	if landed, err := r.contains(target, handed); err != nil || landed {
		return false, err
	}
	return r.keptSince(branch, handed, tip)
}

func (r Repo) keptSince(branch, handed, tip string) (bool, error) {
	newer, err := r.work(handed, tip)
	return err == nil && !slices.ContainsFunc(newer, func(c workCommit) bool { return c.drops == branch }), err
}

// work is the branch that a request was handed over from.
func (q Request) work() string {
	if q.Of != "" {
		return q.Of
	}
	return q.Branch
}

// branchOf returns the branch that some work is on. It differs from its name if that branch
// went on after the work was handed over.
func (u *unlanded) branchOf(name string) string {
	if of := u.of[name]; of != "" {
		return of
	}
	return name
}

// branches lists the ones that the remote has.
func (u *unlanded) branches() (names []string) {
	for name := range u.tips {
		if u.of[name] == "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// passBy notes which work can't hold up what its own branch has on top. If it failed,
// that may well have the fix. If the branch has a pull request, people approve what
// is there now, so nothing older lands by itself.
func (u *unlanded) passBy(rep *QueueReport, requests []Request) {
	u.passed = map[string]bool{}
	for _, q := range requests {
		if q.Of != "" && (rep.failed(q) || rep.Pulls.has(q.Of)) {
			u.passed[q.Branch] = true
		}
	}
}

func (p *Pulls) has(branch string) bool {
	if p == nil {
		return false
	}
	_, ok := p.Open[branch]
	return ok
}

// staysInLine lists what was handed over from a branch and still goes ahead of a newer
// commit there. Handing that over takes the place of the rest.
func (r Repo) staysInLine(state *submissionState, branch, head, ref string) (stays []marker, err error) {
	if goOn, err := state.leavesInLine(); err != nil || !goOn || isHotfixBranch(string(state.target)) {
		return nil, err
	}
	markers, err := state.markers()
	if err != nil {
		return nil, err
	}
	rep, err := state.report()
	if err != nil {
		return nil, err
	}
	if rep.Pulls.has(branch) {
		return nil, nil // people approve all of it
	}
	for _, m := range markers {
		if m.branch != branch || m.head == head || m.stack != nil || rep.returned(RequestID(m.id)) != nil {
			continue
		}
		if on, err := r.wentOn(branch, m.head, head, ref); err != nil {
			return nil, err
		} else if on {
			stays = append(stays, m)
		}
	}
	return stays, nil
}
