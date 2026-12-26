package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// A hotfix goes on top of what an environment runs, without all that landed since. It lands
// on a branch that trib makes for that when the first one comes, off the commit that runs
// there. The first parents of that branch are the hotfixes, back to a commit that the
// main branch has been at.
//
// So the two branches part, and trib brings them together again: it merges each hotfix into
// the main branch. If that doesn't work, a person lands something else there that names the
// hotfix. Nothing from the main branch can replace a hotfix without having one or the other.
// Once something does, the hotfix branch is gone.

const (
	// skipTrailer names the checks that a hotfix goes without for now, and reasonTrailer says
	// why. They count on a hotfix branch and nowhere else.
	skipTrailer   = "Trib-Skip"
	reasonTrailer = "Trib-Skip-Reason"
	// hotfixTrailer is in what brings a hotfix to the main branch in another form, and names it.
	hotfixTrailer = "Trib-Hotfix"
	// hotfixForTrailer is in the commits of a branch that trib hotfix made, and names the stage
	// that they are for. It only tells people what the branch is.
	hotfixForTrailer = "Trib-Hotfix-For"
)

func hotfixBranch(stage string) string { return protocol.HotfixBranches + stage }

func isHotfixBranch(branch string) bool { return strings.HasPrefix(branch, protocol.HotfixBranches) }

// Hotfix is a commit that an environment runs, or is about to, and that didn't come from the
// main branch.
type Hotfix struct {
	Commit
	Skipped []string `json:"skipped,omitempty"` // the checks it went without
	Why     string   `json:"why,omitempty"`     // the reason given for that
	// Checks has how those that it landed without did afterwards, as far as they have got.
	Checks []CheckStatus `json:"checks,omitempty"`
	// Later has the checks that the stage's rules let wait until it had landed. They are in
	// Checks too.
	Later    []string     `json:"later,omitempty"`
	Attested *Attestation `json:"attested,omitempty"`
	Log      string       `json:"output,omitempty"` // of those that failed
	Live     bool         `json:"live"`             // whether the environment runs it
	// In is the commit that brought it to the main branch, and How is merged, or matched if
	// that only names it. Both are empty as long as there is none.
	In  string `json:"in,omitempty"`
	How string `json:"how,omitempty"`
}

// HotfixLine is what there is besides the main branch for an environment.
type HotfixLine struct {
	Branch string   `json:"branch"`
	Tip    string   `json:"tip"`   // its newest commit
	Base   string   `json:"base"`  // the commit of the main branch that it is on top of
	Fixes  []Hotfix `json:"fixes"` // newest first
	// Requests is work that was handed over to become a hotfix and hasn't landed there.
	Requests []Request `json:"requests"`
	// Merge is how merging it into the main branch is getting on, while that is needed.
	Merge *Request `json:"merge,omitempty"`
}

// hotfixReport is what trib watch keeps about the hotfixes of a stage.
type hotfixReport struct {
	Running string      `json:"running"` // what the environment ran when it last looked
	Runs    []hotfixRun `json:"runs,omitempty"`
}

// hotfixRun is about the checks that a hotfix landed without, which run once it has landed.
type hotfixRun struct {
	Commit string        `json:"commit"`
	Checks []CheckStatus `json:"checks"`
	Log    string        `json:"output,omitempty"`
	Ended  *time.Time    `json:"ended,omitempty"`
}

func (rep hotfixReport) run(commit string) *hotfixRun {
	if i := slices.IndexFunc(rep.Runs, func(r hotfixRun) bool { return r.Commit == commit }); i >= 0 {
		return &rep.Runs[i]
	}
	return nil
}

// hotfixFor returns the stage that a branch was made for with trib hotfix, if it was.
func (r Repo) hotfixFor(ctx context.Context, branch string) string {
	stage, err := r.commands().Run(ctx, "config", "--get", "branch."+branch+"."+hotfixSetting)
	if err != nil {
		return "" // git says so too if there is no such setting
	}
	return stage
}

// at returns the ref that has a branch as the remote had it last.
func (r Repo) at(branch string) string {
	if isHotfixBranch(branch) {
		return protocol.Branches + branch // which not everybody's git fetches
	}
	return remoteBranchRef(branch)
}

// newest returns the last commit of a branch. A hotfix branch that isn't there yet starts at
// what the environment runs.
func (r Repo) newest(branch string) (string, error) {
	if !isHotfixBranch(branch) {
		return r.commit(r.at(branch))
	}
	if tip, err := r.ref(r.at(branch)); err != nil || tip != "" {
		return tip, err
	}
	stage := strings.TrimPrefix(branch, protocol.HotfixBranches)
	_, running, err := r.tag(Stage{Name: stage}.EnvironmentTag())
	if err == nil && running == "" {
		err = fmt.Errorf("it isn't known what %s runs", stage)
	}
	return running, err
}

// offLine lists the commits that lead to one from a commit that ref has been at, newest
// first and without that one. There are none if ref has been at the commit itself, and no
// base if the two have nothing in common.
func (r Repo) offLine(commit, ref string) (base string, own []string, err error) {
	line, err := r.mainline(ref)
	if err != nil {
		return "", nil, err
	}
	return r.offMainline(commit, line)
}

func (r Repo) offMainline(commit string, line []string) (base string, own []string, err error) {
	if slices.Contains(line, commit) {
		return commit, nil, nil
	}
	on := make(map[string]bool, len(line))
	for _, c := range line {
		on[c] = true
	}
	theirs, err := r.mainline(commit)
	if err != nil {
		return "", nil, err
	}
	for i, c := range theirs {
		if on[c] {
			return c, theirs[:i], nil
		}
	}
	return "", nil, nil
}

// said returns the values of a trailer in a commit message, wherever it is in there.
func said(message, trailer string) (values []string) {
	for line := range strings.Lines(message) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), trailer+":"); ok {
			values = append(values, strings.TrimSpace(value))
		}
	}
	return values
}

// words splits a list of names with commas or spaces between them.
func words(values []string) []string {
	return strings.FieldsFunc(strings.Join(values, ","), func(c rune) bool { return c == ',' || c == ' ' })
}

// skips returns the checks that some commits say they skip, and why. The span is one
// commit, or several with two dots.
func (r Repo) skips(span string) (checks []string, why string, err error) {
	args := []string{"log", "--format=%B", span}
	if !strings.Contains(span, "..") {
		args = []string{"log", "-1", "--format=%B", span}
	}
	out, err := r.git(args...)
	if err != nil || !strings.Contains(out, skipTrailer+":") {
		return nil, "", err
	}
	checks = words(said(out, skipTrailer))
	slices.Sort(checks)
	return slices.Compact(checks), strings.Join(said(out, reasonTrailer), "; "), nil
}

// mended finds the commit that brought a hotfix to ref, which its base is on, and says how. It
// leaves out what was reverted or quarantined since.
func (r Repo) mended(fix, base, ref string) (in, how string, err error) {
	found := func(commit string) (bool, error) {
		landing, err := r.arrival(commit, ref)
		if err != nil {
			return false, err
		}
		gone, err := r.undone(landing, ref)
		if err != nil || gone {
			return false, err
		}
		in = landing
		return true, nil
	}
	if on, err := r.contains(ref, fix); err != nil {
		return "", "", err
	} else if on {
		if ok, err := found(fix); ok || err != nil {
			return in, "merged", err
		}
	}
	parents, err := r.git("log", "-1", "--format=%P", fix)
	if err != nil {
		return "", "", err
	}
	names := append([]string{fix}, strings.Fields(parents)[1:]...) // people may name what landed
	out, err := r.git("log", "-z", "--grep=^"+hotfixTrailer+":", "--format=%H%n%B", base+".."+ref)
	if err != nil {
		return "", "", err
	}
	for entry := range strings.SplitSeq(out, "\x00") {
		commit, message, _ := strings.Cut(entry, "\n")
		for _, name := range words(said(message, hotfixTrailer)) {
			if len(name) < 7 || !slices.ContainsFunc(names, func(id string) bool { return strings.HasPrefix(id, name) }) {
				continue
			}
			if ok, err := found(commit); ok || err != nil {
				return in, "matched", err
			}
		}
	}
	return "", "", nil
}

// arrival returns the first commit that ref was at which has another one.
func (r Repo) arrival(commit, ref string) (string, error) {
	line, err := r.mainline(ref)
	if err != nil || slices.Contains(line, commit) {
		return commit, err
	}
	out, err := r.git("rev-list", "--ancestry-path", "--first-parent", commit+".."+ref)
	if all := strings.Fields(out); err == nil && len(all) > 0 {
		return all[len(all)-1], nil
	}
	return commit, err
}

// undone says whether a commit that ref was at has been taken out again.
func (r Repo) undone(commit, ref string) (bool, error) {
	span := commit + ".." + ref
	revert, manual := "--grep=^"+revertTrailer+": "+commit, "--grep=This reverts commit "+commit
	// Usually nothing took the fix out. Search for all ways it could
	// have happened in one walk of the first parents.
	out, err := r.git("log", "--first-parent", "--max-count=1", "--format=%H",
		revert, manual, "--grep=^"+quarantineTrailer+": "+commit, span)
	if err != nil || out == "" {
		return false, err
	}
	back, err := r.putBack(commit, span)
	if err != nil || back == "" {
		return back == "", err
	}
	// Putting a quarantined fix back doesn't cancel a separate revert.
	out, err = r.git("log", "--first-parent", "--max-count=1", "--format=%H", revert, manual, span)
	return out != "", err
}

// missing lists the hotfixes up to a commit that ref doesn't have in any form.
func (r Repo) missing(tip, ref string) (fixes []string, err error) {
	base, own, err := r.offLine(tip, ref)
	if err != nil || base == "" {
		return nil, err
	}
	for _, fix := range own {
		if in, _, err := r.mended(fix, base, ref); err != nil {
			return nil, err
		} else if in == "" {
			fixes = append(fixes, fix)
		}
	}
	return fixes, nil
}

// isHotfix says whether a commit is on a hotfix branch, or runs where one was.
func (r Repo) isHotfix(commit string) (bool, error) {
	out, err := r.git("for-each-ref", "--format=%(objectname)", protocol.Branches+protocol.HotfixBranches, "refs/tags/env")
	if err != nil {
		return false, err
	}
	for tip := range strings.FieldsSeq(out) {
		if on, err := r.contains(tip, commit); err != nil || on {
			return on, err
		}
	}
	return false, nil
}

// batchMends checks the union once. Only when a commit names a fix
// do we need to know which of the incoming tips can reach it.
func (r Repo) batchMends(head string, work []Request) (map[string][]string, error) {
	var tips []string
	for _, q := range work {
		if len(q.mends) == 0 {
			tips = append(tips, q.SHA)
		}
	}
	if len(tips) == 0 {
		return nil, nil
	}
	out, err := r.log(head, tips, "-z", "--format=%H %P%n%B")
	if err != nil || !strings.Contains(out, hotfixTrailer+":") {
		return nil, err
	}

	parents := map[string][]string{}
	fixes := map[string][]string{}
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		line, message, ok := strings.Cut(entry, "\n")
		id, rest, space := strings.Cut(line, " ")
		if !ok || !space || !isID(id) {
			return nil, fmt.Errorf("unexpected commit in hotfix history: %q", line)
		}
		parents[id] = strings.Fields(rest)
		if names := words(said(message, hotfixTrailer)); len(names) > 0 {
			fixes[id] = names
		}
	}
	if len(fixes) == 0 {
		return nil, nil
	}
	byTip := make(map[string][]string)
	for _, tip := range tips {
		var names []string
		for id := range reachable(parents, tip) {
			names = append(names, fixes[id]...)
		}
		slices.Sort(names)
		byTip[tip] = slices.Compact(names)
	}
	return byTip, nil
}

func (r Repo) hotfixTitle(tip string, fixes []string) string {
	if found, err := r.history(tip, 0, 1); err == nil && len(found) > 0 && len(fixes) == 1 {
		return found[0].Title
	}
	return fmt.Sprintf("%d hotfixes", len(fixes))
}
