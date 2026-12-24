package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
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

// hotfixBranches is where those branches are, by the stage that has the environment.
const hotfixBranches = "trib/hotfix/"

// hotfixRefs holds a hotfixReport for each stage that had one.
const hotfixRefs = tribRefs + "hotfixes/"

const (
	// skipTrailer names the checks that a hotfix goes without for now, and reasonTrailer says
	// why. They count on a hotfix branch and nowhere else.
	skipTrailer   = "Trib-Skip"
	reasonTrailer = "Trib-Skip-Reason"
	// hotfixTrailer is in what brings a hotfix to the main branch in another form, and names it.
	hotfixTrailer = "Trib-Hotfix"
)

func hotfixBranch(stage string) string { return hotfixBranches + stage }

func isHotfixBranch(branch string) bool { return strings.HasPrefix(branch, hotfixBranches) }

// Hotfix is a commit that an environment runs, or is about to, and that didn't come from the
// main branch.
type Hotfix struct {
	Commit
	Skipped []string `json:"skipped,omitempty"` // the checks it went without
	Why     string   `json:"why,omitempty"`     // the reason given for that
	// Checks has how the skipped ones did afterwards, as far as they have got.
	Checks []CheckStatus `json:"checks,omitempty"`
	Log    string        `json:"output,omitempty"` // of those that failed
	Live   bool          `json:"live"`             // whether the environment runs it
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

// hotfixRun is about the checks that a hotfix skipped, which run once it has landed.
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

// at returns the ref that has a branch as the remote had it last.
func (r Repo) at(branch string) string {
	if isHotfixBranch(branch) {
		return branchRefs + branch // which not everybody's git fetches
	}
	return remoteName + "/" + branch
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
	stage := strings.TrimPrefix(branch, hotfixBranches)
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
	if err != nil || slices.Contains(line, commit) {
		return commit, nil, err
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
	out, err := r.git("log", "--first-parent", "--max-count=1", "--format=%H",
		"--grep=^"+revertTrailer+": "+commit, "--grep=This reverts commit "+commit, span)
	if err != nil || out != "" {
		return out != "", err
	}
	out, err = r.git("log", "--first-parent", "--max-count=1", "--format=%H", "--grep=^"+quarantineTrailer+": "+commit, span)
	if err != nil || out == "" {
		return false, err
	}
	back, err := r.putBack(commit, span)
	return back == "", err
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

// hotfixes returns the hotfixes that a stage runs or that wait to go there, as far as the
// commit from which they are counted has them. It returns nil if there are none.
func (t *Trib) hotfixes(ref, stage, tip string) (line *HotfixLine, err error) {
	base, own, err := t.repo.offLine(tip, ref)
	if err != nil || base == "" || len(own) == 0 {
		return nil, err
	}
	var rep hotfixReport
	if err := t.repo.readReport(hotfixRefs+stage, &rep); err != nil {
		return nil, err
	}
	_, running, err := t.repo.tag(Stage{Name: stage}.EnvironmentTag())
	if err != nil {
		return nil, err
	}
	commits, err := t.repo.history(tip, 0, len(own))
	if err != nil {
		return nil, err
	}
	line = &HotfixLine{Branch: hotfixBranch(stage), Tip: tip, Base: base, Requests: []Request{}}
	for _, c := range commits {
		fix := Hotfix{Commit: c}
		if fix.Skipped, fix.Why, err = t.repo.skips(c.SHA); err != nil {
			return nil, err
		}
		if run := rep.run(c.SHA); run != nil {
			fix.Checks, fix.Log = run.Checks, run.Log
		}
		if running != "" {
			if fix.Live, err = t.repo.contains(running, c.SHA); err != nil {
				return nil, err
			}
		}
		if fix.In, fix.How, err = t.repo.mended(c.SHA, base, ref); err != nil {
			return nil, err
		}
		line.Fixes = append(line.Fixes, fix)
	}
	return line, nil
}

// hotfixTip returns the newest hotfix of a stage, or what it runs if that has more. It is
// empty if there is no hotfix branch and what runs there is unknown.
func (r Repo) hotfixTip(stage string) (string, error) {
	tip, err := r.ref(r.at(hotfixBranch(stage)))
	if err != nil {
		return "", err
	}
	_, running, err := r.tag(Stage{Name: stage}.EnvironmentTag())
	if err != nil || tip == "" {
		return running, err
	}
	if running != "" {
		if on, err := r.contains(tip, running); err != nil {
			return "", err
		} else if !on {
			return running, nil // the branch is about to go
		}
	}
	return tip, nil
}

// hotfixLine is what a snapshot says about the hotfixes of a stage. It is nil if there is
// nothing to say.
func (t *Trib) hotfixLine(ref string, stage Stage, q *Queue) (*HotfixLine, error) {
	tip, err := t.repo.hotfixTip(stage.Name)
	if err != nil || tip == "" {
		return nil, err
	}
	line, err := t.hotfixes(ref, stage.Name, tip)
	if err != nil {
		return nil, err
	}
	branch := hotfixBranch(stage.Name)
	if asked, err := t.repo.markers(branch); err != nil {
		return nil, err
	} else if len(asked) > 0 {
		theirs, err := t.queue(branch, tip)
		if err != nil {
			return nil, err
		}
		if len(theirs.Requests) > 0 {
			if line == nil {
				line = &HotfixLine{Branch: branch, Tip: tip, Base: tip, Fixes: []Hotfix{}}
			}
			line.Requests = theirs.Requests
		}
	}
	if line != nil && q != nil {
		if i := slices.IndexFunc(q.Requests, func(r Request) bool { return r.Branch == branch }); i >= 0 {
			line.Merge = &q.Requests[i]
		}
	}
	return line, nil
}

// hotfixStage has the checks that a hotfix for a stage needs before it lands, which are those of
// the stages before it. What needs an environment is left out, since hotfixes only go to one.
func hotfixStage(config *Config, stage string, skipped []string) (Stage, error) {
	if _, err := config.Stage(stage); err != nil {
		return Stage{}, err
	}
	// It takes the place of the first stage, so these checks go before all others.
	s := Stage{Name: config.Stages[0].Name}
	for _, before := range config.Stages {
		if before.Name == stage {
			break
		}
		if before.Environment != "" {
			continue
		}
		for _, c := range before.Checks {
			if !slices.Contains(s.Checks, c) && !slices.Contains(skipped, c) {
				s.Checks = append(s.Checks, c)
			}
		}
	}
	return s, nil
}

// unproven says why a hotfix can't go to a stage, if it can't. It has to have passed all checks
// that it doesn't say it skips.
func (t *Trib) unproven(stage, commit string) (string, error) {
	config, err := t.repo.config(commit)
	if err != nil {
		return err.Error(), nil
	}
	skipped, _, err := t.repo.skips(commit)
	if err != nil {
		return "", err
	}
	s, err := hotfixStage(config, stage, skipped)
	if err != nil {
		return err.Error(), nil
	}
	found, _, err := t.repo.evidence(commit)
	if err != nil {
		return "", err
	}
	checks, err := t.planChecks(config, s, commit, found)
	if err != nil {
		return "", err
	}
	checks = slices.DeleteFunc(checks, func(c plannedCheck) bool { return c.evidence != "" })
	if len(checks) > 0 {
		return fmt.Sprintf("nothing says that %s passed %s", short(commit), strings.Join(names(checks), ", ")), nil
	}
	return "", nil
}

// refuseHotfixes says why a commit can't go to a stage because of hotfixes, if so: it is one
// that can't go there, or it lacks one that is there. It returns fix if the commit is a hotfix.
func (t *Trib) refuseHotfixes(ref, stage, from, to string) (fix bool, why string, err error) {
	line, err := t.repo.mainline(ref)
	if err != nil {
		return false, "", err
	}
	branch := t.repo.at(hotfixBranch(stage))
	tip, err := t.repo.ref(branch)
	if err != nil {
		return false, "", err
	}
	if !slices.Contains(line, to) {
		if tip == "" {
			return false, "", nil
		}
		if _, own, err := t.repo.offLine(tip, ref); err != nil || !slices.Contains(own, to) {
			return false, "", err
		}
		// Going back to an earlier one is fine too.
		if related, err := t.related(from, to); err != nil {
			return true, "", err
		} else if !related {
			return true, fmt.Sprintf("%s runs %s now, which %s isn't on top of", stage, short(from), short(to)), nil
		}
		why, err = t.unproven(stage, to)
		return true, why, err
	}
	seen := map[string]bool{}
	for _, tip := range []string{tip, from} {
		if tip == "" {
			continue
		}
		base, own, err := t.repo.offLine(tip, ref)
		if err != nil {
			return false, "", err
		}
		if at := slices.Index(line, base); len(own) == 0 || at < 0 || at <= slices.Index(line, to) {
			continue // going back takes them away on purpose
		}
		for _, fix := range own {
			if seen[fix] {
				continue
			}
			seen[fix] = true
			if in, _, err := t.repo.mended(fix, base, to); err != nil {
				return false, "", err
			} else if in == "" {
				about, err := t.repo.history(fix, 0, 1)
				if err != nil {
					return false, "", err
				}
				return false, fmt.Sprintf("it lacks the hotfix %s (%s). Promote a newer commit that has it, or land something with the trailer %s: %s that takes its place",
					short(fix), about[0].Title, hotfixTrailer, short(fix)), nil
			}
		}
	}
	return false, "", nil
}

// related says whether one of two commits leads to the other.
func (t *Trib) related(a, b string) (bool, error) {
	if a == "" || b == "" {
		return true, nil
	}
	if on, err := t.repo.contains(a, b); err != nil || on {
		return on, err
	}
	return t.repo.contains(b, a)
}

// runsHotfix says whether an environment runs a hotfix that may be checked there, though
// the stage before has never seen it.
func (t *Trib) runsHotfix(ref, stage, running string) (bool, error) {
	base, own, err := t.repo.offLine(running, ref)
	if err != nil || base == "" || len(own) == 0 {
		return false, err
	}
	why, err := t.unproven(stage, running)
	return why == "", err
}

// stray says what a branch has that doesn't belong in a hotfix: commits that the main
// branch got after what the environment runs.
func (r Repo) stray(work, head, ref string) (string, error) {
	base, err := r.git("merge-base", work, ref)
	if exitCode(err) == 1 {
		return "", nil // merging it says so
	} else if err != nil {
		return "", err
	}
	on, err := r.contains(head, base)
	if err != nil || on {
		return "", err
	}
	n, err := r.count(head, base)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("it also has %s that landed since, up to %s. Move only the fix: git rebase --onto %s %s", commits(n), short(base), short(head), short(base)), nil
}

// hotfixer lands hotfixes and looks after them, apart from the rest of Watch. They can't
// wait for what else is being checked.
type hotfixer struct {
	*Trib
	branch string // the main one
	every  time.Duration
	by     map[string]*hotfixing // by stage
	said   string                // the last problem, so that it is only mentioned once
}

// hotfixing is that for one stage.
type hotfixing struct {
	*lander
	mu   sync.Mutex // guards what follows
	kept hotfixReport
	busy bool // whether skipped checks are running
	wg   sync.WaitGroup
}

// startHotfixing does that until ctx is cancelled. The returned function waits for the end.
func (t *Trib) startHotfixing(ctx context.Context, branch string, every time.Duration) (wait func()) {
	h := &hotfixer{Trib: newTrib(t.repo, apart(t.backend), t.out), branch: branch, every: every, by: map[string]*hotfixing{}}
	h.events, h.page = t.events, t.page
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			busy, err := h.round(ctx)
			problem := ""
			if err != nil {
				problem = err.Error()
			}
			if problem != "" && problem != h.said && ctx.Err() == nil {
				fmt.Fprintf(h.out, "trouble with hotfixes: %s\n", problem)
			}
			h.said = problem
			pause := every
			if busy && err == nil {
				pause = 0
			}
			select {
			case <-ctx.Done():
				for _, s := range h.by {
					s.wg.Wait()
				}
				return
			case <-time.After(pause):
			}
		}
	}()
	return func() { <-done }
}

func (h *hotfixer) round(ctx context.Context) (busy bool, err error) {
	ref := h.repo.at(h.branch)
	config, err := h.repo.config(ref)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(config.Stages, func(s Stage) bool { return s.Environment != "" }) {
		return false, nil
	}
	// The rest of Watch fetches too, unless it is busy with something.
	if !h.repo.fetchedWithin(2*h.every) && !(h.page.quiet() && h.repo.fetchedWithin(catchUp)) {
		if err := h.repo.fetch(ctx, h.branch); err != nil {
			return false, err
		}
	}
	var errs []error
	for _, stage := range config.Stages[1:] {
		if stage.Environment == "" {
			continue
		}
		more, err := h.tend(ctx, config, ref, stage)
		if err != nil && ctx.Err() == nil {
			errs = append(errs, fmt.Errorf("%s: %w", stage.Name, err))
		}
		busy = busy || more
	}
	return busy, errors.Join(errs...)
}

// tend moves the hotfixes of a stage along by one step.
func (h *hotfixer) tend(ctx context.Context, config *Config, ref string, stage Stage) (busy bool, err error) {
	branch := hotfixBranch(stage.Name)
	tip, err := h.repo.ref(h.repo.at(branch))
	if err != nil {
		return false, err
	}
	asked, err := h.repo.markers(branch)
	if err != nil || tip == "" && len(asked) == 0 {
		return false, err
	}
	_, running, err := h.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return false, err
	}
	if running == "" {
		return false, fmt.Errorf("it isn't known what it runs, so nothing can go on top of that")
	}
	s := h.by[stage.Name]
	if s == nil {
		s = &hotfixing{lander: &lander{Trib: newTrib(h.repo, h.backend, h.out), branch: branch, hotfix: stage.Name, main: ref, every: h.every}}
		s.events, s.page = h.events, h.page
		s.live = &reporter{wake: make(chan struct{}, 1)}
		s.live.open(h.repo, config.Stages[0].Name, false)
		h.repo.readReport(queueRefs+branch, &s.report)
		data, _ := json.Marshal(s.report)
		s.published = string(data)
		s.report.RequestRefs, s.report.RequestBranches = true, true
		if err := h.repo.readReport(hotfixRefs+stage.Name, &s.kept); err != nil {
			return false, err
		}
		h.by[stage.Name] = s
	}
	if gone, err := s.track(ctx, ref, tip, running); err != nil {
		return false, err
	} else if gone {
		return true, nil
	}
	if tip != "" {
		if err := s.makeUp(ctx, ref, tip); err != nil {
			return false, err
		}
	}
	if len(asked) == 0 {
		return false, nil
	}
	// Whatever is being deployed now is what the next one has to go on top of.
	if deploying, err := h.deploying(stage.Name); err != nil || deploying {
		return false, err
	}
	head := tip
	if head == "" {
		head = running
	}
	busy, err = s.landNext(ctx, config, ref, head)
	s.report.Checking, s.report.With, s.report.Error = nil, nil, ""
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	} else if err != nil {
		s.report.Error = err.Error()
	}
	return busy, errors.Join(err, s.publish(ctx))
}

// deploying says whether a promotion of a stage is under way.
func (t *Trib) deploying(stage string) (bool, error) {
	id, asked, err := t.asked(stage)
	if err != nil || id == "" {
		return false, err
	}
	rep, err := t.repo.promotions(stage)
	if err != nil {
		return false, err
	}
	now := rep.answer(id)
	return now.Ended == nil && (now.ID != "" || time.Since(asked.Time) < AskFresh), nil
}

// track ends the hotfix branch once the environment has moved on from it, to something that
// came another way or back to what it ran before. It reports whether it did that.
func (s *hotfixing) track(ctx context.Context, ref, tip, running string) (gone bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.kept.Running
	if was == running {
		return false, nil
	}
	next := hotfixReport{Running: running, Runs: s.kept.Runs}
	if tip == "" {
		return false, s.keep(ctx, next, alongside{})
	}
	base, own, err := s.repo.offLine(tip, ref)
	if err != nil {
		return false, err
	}
	line := append(slices.Clone(own), base)
	at, before := slices.Index(line, running), slices.Index(line, was)
	if at >= 0 && (before < 0 || at <= before) {
		return false, s.keep(ctx, next, alongside{})
	}
	next.Runs = nil
	name := "refs/heads/" + s.branch
	with := alongside{leases: []string{"--force-with-lease=" + name + ":" + tip}, refs: []string{":" + name},
		updates: "delete " + branchRefs + s.branch + "\n"}
	if err := s.keep(ctx, next, with); err != nil {
		return false, err
	}
	fmt.Fprintf(s.out, "%s runs %s now, so its hotfix branch is gone\n", s.hotfix, short(running))
	return true, nil
}

// keep shares a new report. It needs mu.
func (s *hotfixing) keep(ctx context.Context, rep hotfixReport, with alongside, events ...Event) error {
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	if err := s.events.flush(ctx, with, changing(events, strings.TrimPrefix(hotfixRefs, tribRefs)+s.hotfix, data)...); err != nil {
		return err
	}
	s.kept = rep
	s.page.tell()
	return nil
}

// makeUp starts running the checks that hotfixes skipped, one hotfix at a time.
func (s *hotfixing) makeUp(ctx context.Context, ref, tip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return nil
	}
	_, own, err := s.repo.offLine(tip, ref)
	if err != nil {
		return err
	}
	for _, commit := range own {
		if run := s.kept.run(commit); run != nil && run.Ended != nil {
			continue
		}
		skipped, _, err := s.repo.skips(commit)
		if err != nil {
			return err
		}
		if len(skipped) == 0 {
			continue
		}
		config, err := s.repo.config(commit)
		if err != nil {
			return err
		}
		stage, err := hotfixStage(config, s.hotfix, nil)
		if err != nil {
			return err
		}
		stage.Checks = slices.DeleteFunc(stage.Checks, func(c string) bool { return !slices.Contains(skipped, c) })
		found, _, err := s.repo.evidence(commit)
		if err != nil {
			return err
		}
		t := newTrib(s.repo, s.backend, s.out)
		checks, err := t.planChecks(config, stage, commit, found)
		if err != nil {
			return err
		}
		if err := s.noteRun(ctx, hotfixRun{Commit: commit, Checks: checkStatuses(checks)}); err != nil {
			return err
		}
		fmt.Fprintf(s.out, "%s: running what the hotfix %s skipped\n", s.hotfix, short(commit))
		s.busy = true
		s.wg.Go(func() { s.runSkipped(ctx, t, commit, checks) })
		return nil
	}
	return nil
}

func (s *hotfixing) runSkipped(ctx context.Context, t *Trib, commit string, checks []plannedCheck) {
	run := hotfixRun{Commit: commit, Checks: checkStatuses(checks)}
	var mu sync.Mutex
	_, err := t.runChecks(ctx, commit, checks, func(i int, change func(*CheckStatus)) {
		mu.Lock()
		defer mu.Unlock()
		change(&run.Checks[i])
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	var f *failure
	if err != nil && !errors.As(err, &f) {
		if ctx.Err() == nil {
			fmt.Fprintf(s.out, "couldn't run what the hotfix %s skipped, trying again: %v\n", short(commit), err)
		}
		return
	}
	if f != nil {
		run.Log = tail(f.output)
		fmt.Fprintf(s.out, "the hotfix %s fails %s, which it skipped\n", short(commit), strings.Join(names(f.checks), ", "))
	}
	for i := range run.Checks {
		if run.Checks[i].Evidence != "" {
			run.Checks[i].State = "passed"
		}
	}
	now := time.Now().UTC()
	run.Ended = &now
	if err := s.noteRun(ctx, run); err != nil && ctx.Err() == nil {
		fmt.Fprintf(s.out, "couldn't write down how the hotfix %s did: %v\n", short(commit), err)
	}
}

// noteRun puts a run into the report. It needs mu.
func (s *hotfixing) noteRun(ctx context.Context, run hotfixRun) error {
	next := hotfixReport{Running: s.kept.Running, Runs: slices.Clone(s.kept.Runs)}
	if old := next.run(run.Commit); old != nil {
		*old = run
	} else {
		next.Runs = append(next.Runs, run)
	}
	return s.keep(ctx, next, alongside{})
}

// landNext lands the oldest hotfix that was handed over, or hands it back. They go one at a
// time, because each can skip other checks.
func (s *hotfixing) landNext(ctx context.Context, config *Config, ref, head string) (busy bool, err error) {
	requests, stale, err := s.repo.scan(s.branch, head)
	if err != nil {
		return false, err
	}
	s.cleanRequests(ctx, stale)
	s.about = map[string]Request{}
	for _, q := range requests {
		s.about[q.id()] = q
	}
	s.report.Returned = slices.DeleteFunc(s.report.Returned, func(v Verdict) bool { return s.about[v.Request].SHA == "" })
	was := s.report.Behind
	s.report.Behind = nil
	if len(requests) == 0 {
		return false, nil
	}
	u, err := s.repo.unlanded(s.branch, head, requests)
	if err != nil {
		return false, err
	}
	if err := s.learnPulls(ctx, config, u, requests); err != nil {
		return false, err
	}
	for _, q := range requests {
		if verdict(s.report.Returned, q.id()) != nil {
			continue
		}
		v, err := s.approval(u, config, head, q)
		if err != nil {
			return false, err
		}
		if v != nil {
			v.Request, v.Time = q.id(), time.Now()
			if old := verdict(was, q.id()); old != nil && old.Why == v.Why {
				v.Time = old.Time
			}
			s.report.Behind = append(s.report.Behind, *v)
			continue
		}
		why, err := s.repo.stray(q.SHA, head, ref)
		if err != nil {
			return false, err
		}
		if why == "" {
			if q.skipped, q.why, err = s.repo.skips(head + ".." + q.SHA); err != nil {
				return false, err
			}
			if len(q.skipped) > 0 && q.why == "" {
				why = fmt.Sprintf("it skips %s and doesn't say why. Add a trailer %s: with the reason", strings.Join(q.skipped, ", "), reasonTrailer)
			}
		}
		if why != "" {
			s.handBack(Verdict{Request: q.id(), Time: time.Now(), Why: why})
			return true, nil
		}
		a, err := s.land(ctx, head, []Request{q})
		switch {
		case err != nil:
			return false, err
		case a.landed:
			s.events.record(Event{Kind: HotfixLanded, Stage: s.hotfix, Commit: a.commits[0], Branch: q.Branch, Title: q.Title, By: q.Author, Checks: q.skipped, Why: q.why})
		case len(a.conflicts) > 0:
			s.handBack(a.conflicts[0])
		case a.why != "":
			s.handBack(Verdict{Request: q.id(), Time: time.Now(), Why: a.why, Log: a.output, Checks: names(a.failed)})
		}
		return true, nil // or the environment changed, and it goes on top of something else
	}
	return false, nil
}

// movedOn says whether the environment changed since a hotfix was put on top of what runs
// there, or is about to.
func (l *lander) movedOn(ctx context.Context, head string) (bool, error) {
	if err := l.repo.fetch(ctx, l.main[len(remoteName)+1:]); err != nil {
		return false, err
	}
	now, err := l.repo.newest(l.branch)
	if err != nil || now != head {
		return err == nil, err
	}
	_, running, err := l.repo.tag(Stage{Name: l.hotfix}.EnvironmentTag())
	if err != nil {
		return false, err
	}
	if on, err := l.repo.contains(head, running); err != nil || !on {
		return err == nil, err
	}
	return l.deploying(l.hotfix)
}

// retryHotfix lets a hotfix that was handed back have another go, once the branch has changed
// so that this may help. Nobody hands it over, so nobody can do that again.
func (l *lander) retryHotfix(head string, requests []Request) error {
	for _, q := range requests {
		v := verdict(l.report.Returned, q.id())
		if !isHotfixBranch(q.Branch) || v == nil || l.retried == head {
			continue
		}
		l.retried = head
		if len(v.Checks) > 0 && !strings.Contains(v.Why, brokenAnyway) {
			continue // it is the hotfix that fails
		}
		_, why, err := l.repo.merge(head, q.SHA, l.branch)
		if err != nil {
			return err
		}
		if why == "" {
			l.report.Returned = slices.DeleteFunc(l.report.Returned, func(o Verdict) bool { return o.Request == q.id() })
		}
	}
	return nil
}

// byHand is what to add if a hotfix couldn't be merged into the main branch.
func (q Request) byHand(branch string) string {
	var fixes []string
	for _, fix := range q.mends {
		fixes = append(fixes, short(fix))
	}
	return fmt.Sprintf(". This is a hotfix, so %s needs it before the next promotion. Merge %s into a branch off %s by hand and land that, "+
		"or land a better fix that says %s: %s", branch, short(q.SHA), branch, hotfixTrailer, strings.Join(fixes, ", "))
}

// LandHotfix is Land for work that goes on top of what a stage's environment runs.
func (t *Trib) LandHotfix(ctx context.Context, main, stage, title string, wait bool, limit, every time.Duration) error {
	branch, err := t.repo.git("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || branch == main {
		return fmt.Errorf("a hotfix needs a branch of its own; make one with trib hotfix %s fix/something", stage)
	}
	ref, base, err := t.hotfixBase(ctx, main, stage)
	if err != nil {
		return err
	}
	var w Worker
	if err := t.repo.readReport(workerRefs+main, &w); err != nil {
		return err
	}
	if !slices.Contains(w.Capabilities, hotfixCapability) {
		return errors.New("the trib watch that lands work here doesn't know hotfixes yet, so update that first")
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	if why, err := t.repo.stray(head, base, ref); err != nil {
		return err
	} else if why != "" {
		return errors.New("this can't become a hotfix: " + why)
	}
	skipped, why, err := t.repo.skips(base + ".." + head)
	if err != nil {
		return err
	}
	if len(skipped) > 0 && why == "" {
		return fmt.Errorf("this skips %s and doesn't say why; add a trailer %s: with the reason", strings.Join(skipped, ", "), reasonTrailer)
	}
	target := hotfixBranch(stage)
	request, err := t.submit(ctx, head, base, branch, target, title)
	if err != nil {
		return err
	}
	if !wait {
		fmt.Fprintf(t.out, "not waiting; to see whether it landed, run trib hotfix %s\n", stage)
		return nil
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	if err := t.await(ctx, target, branch, request, every); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "it isn't on %s yet; to see what would change and put it there, run\n  trib promote %s\n", stage, stage)
	return nil
}

// hotfixBase returns the commit that the next hotfix goes on top of.
func (t *Trib) hotfixBase(ctx context.Context, main, name string) (ref, base string, err error) {
	ref, shared, err := t.sync(ctx, main)
	if err != nil {
		return "", "", err
	}
	if !shared {
		return "", "", fmt.Errorf("hotfixes need a remote named %s", remoteName)
	}
	config, err := t.repo.config(ref)
	if err != nil {
		return "", "", err
	}
	stage, err := config.Stage(name)
	if err != nil {
		return "", "", err
	}
	if _, later := config.Before(stage); !later || stage.Environment == "" {
		return "", "", fmt.Errorf("%s has no environment, so there is nothing to put a hotfix on top of", name)
	}
	base, err = t.repo.hotfixTip(name)
	if err == nil && base == "" {
		err = fmt.Errorf("it isn't known what %s runs", name)
	}
	return ref, base, err
}

// Hotfix starts a branch for a hotfix, or says how things are if it gets no name for one.
func (t *Trib) Hotfix(ctx context.Context, main, name, branch string) error {
	ref, base, err := t.hotfixBase(ctx, main, name)
	if err != nil {
		return err
	}
	if branch != "" {
		if _, err := t.repo.git("switch", "--no-track", "-c", branch, base); err != nil {
			return err
		}
		fmt.Fprintf(t.out, "made %s off %s, which is what %s runs", branch, short(base), name)
		if _, running, err := t.repo.tag(Stage{Name: name}.EnvironmentTag()); err != nil {
			return err
		} else if running != base {
			fmt.Fprint(t.out, " with the hotfixes that wait to go there")
		}
		fmt.Fprintf(t.out, "\nmend it there, then run\n  trib commit -m \"what it does\"\n  trib land -hotfix %s\n"+
			"if there is no time for a check, skip it for now with trib commit -skip name -why \"the reason\"\n", name)
		return nil
	}
	config, err := t.repo.config(ref)
	if err != nil {
		return err
	}
	stage, err := config.Stage(name)
	if err != nil {
		return err
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return err
	}
	q, err := t.queue(main, head)
	if err != nil {
		return err
	}
	line, err := t.hotfixLine(ref, stage, q)
	if err != nil {
		return err
	}
	if line == nil {
		fmt.Fprintf(t.out, "%s runs %s, which has no hotfixes\nto start one:\n  trib hotfix %s fix/something\n", name, short(base), name)
		return nil
	}
	fmt.Fprintf(t.out, "hotfixes for %s, on top of %s\n", name, short(line.Base))
	line.say(t.out, name)
	return nil
}

// say prints how the hotfixes are doing.
func (h *HotfixLine) say(out io.Writer, stage string) {
	for _, r := range h.Requests {
		fmt.Fprintf(out, "  hotfix %-8s %s (%s)\n", r.State, r.Title, r.Branch)
		if r.Why != "" {
			fmt.Fprintf(out, "           %s\n", r.Why)
		}
	}
	for _, f := range h.Fixes {
		where := "waits to go to " + stage
		if f.Live {
			where = "is on " + stage
		}
		has := "the main branch doesn't have it yet"
		if f.In != "" {
			has = fmt.Sprintf("%s in %s", f.How, short(f.In))
		} else if h.Merge != nil && h.Merge.Why != "" {
			has = h.Merge.Why
		}
		fmt.Fprintf(out, "  hotfix %s %s\n           it %s; %s\n", short(f.SHA), f.Title, where, has)
		if len(f.Skipped) > 0 {
			fmt.Fprintf(out, "           skipped %s: %s%s\n", strings.Join(f.Skipped, ", "), f.Why, f.since())
		}
	}
}

// since says how the skipped checks did afterwards.
func (f Hotfix) since() string {
	by := map[string][]string{}
	for _, c := range f.Checks {
		by[c.State] = append(by[c.State], c.Name)
	}
	said := ""
	for _, state := range []string{"failed", "passed"} {
		if len(by[state]) > 0 {
			said += fmt.Sprintf("; %s %s since", strings.Join(by[state], ", "), state)
		}
	}
	return said
}

// hotfixLines returns the hotfixes of each stage that has some. Work that is on its way there
// isn't on its way to the branch, so this takes it out of the queue's branches.
func (t *Trib) hotfixLines(ref string, config *Config, q *Queue) (map[string]*HotfixLine, error) {
	lines := map[string]*HotfixLine{}
	for _, stage := range config.Stages[1:] {
		if stage.Environment == "" {
			continue
		}
		line, err := t.hotfixLine(ref, stage, q)
		if err != nil {
			return nil, err
		}
		if line == nil {
			continue
		}
		lines[stage.Name] = line
		var there []Branch
		for _, b := range q.Branches {
			on, err := t.repo.contains(line.Tip, b.SHA)
			if err != nil {
				return nil, err
			}
			if !on && !contains(line.Requests, b.SHA) {
				there = append(there, b)
			}
		}
		q.Branches = there
	}
	return lines, nil
}

// lookAtHotfixes adds what a person should know about them before deciding.
func (m *Manifest) lookAtHotfixes() {
	if m.Hotfix {
		m.Look = append(m.Look, "This is a hotfix, so it hasn't been through "+m.After+".")
	}
	for _, f := range m.Hotfixes {
		name := fmt.Sprintf("the hotfix %s (%s)", short(f.SHA), f.Title)
		in := m.Hotfix && slices.ContainsFunc(m.Changes, func(c Change) bool { return c.SHA == f.SHA })
		switch {
		case m.Back && in || m.Back && !m.Hotfix && f.Live && f.In == "":
			m.Look = append(m.Look, "It takes away "+name+".")
		case in && len(f.Skipped) > 0:
			m.Look = append(m.Look, fmt.Sprintf("%s skipped %s: %s%s.", strings.ToUpper(name[:1])+name[1:], strings.Join(f.Skipped, ", "), f.Why, f.since()))
		case !m.Hotfix && f.How == "matched":
			m.Look = append(m.Look, fmt.Sprintf("Instead of %s, it has %s, which says that it takes its place.", name, short(f.In)))
		}
	}
}

// isHotfix says whether a commit is on a hotfix branch, or runs where one was.
func (r Repo) isHotfix(commit string) (bool, error) {
	out, err := r.git("for-each-ref", "--format=%(objectname)", branchRefs+hotfixBranches, "refs/tags/env")
	if err != nil {
		return false, err
	}
	for _, tip := range strings.Fields(out) {
		if on, err := r.contains(tip, commit); err != nil || on {
			return on, err
		}
	}
	return false, nil
}

// mends returns the hotfixes that some work names, because it takes their place.
func (r Repo) mends(head, work string) ([]string, error) {
	out, err := r.git("log", "--format=%B", head+".."+work)
	if err != nil {
		return nil, err
	}
	fixes := words(said(out, hotfixTrailer))
	slices.Sort(fixes)
	return slices.Compact(fixes), nil
}

func (r Repo) hotfixTitle(tip string, fixes []string) string {
	if found, err := r.history(tip, 0, 1); err == nil && len(found) > 0 && len(fixes) == 1 {
		return found[0].Title
	}
	return fmt.Sprintf("%d hotfixes", len(fixes))
}
