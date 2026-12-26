package engine

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jonnii/trib/internal/protocol"
)

// hotfixes returns the hotfixes that a stage runs or that wait to go there, as far as the
// commit from which they are counted has them. It returns nil if there are none.
func (t *Trib) hotfixes(ref, stage, tip string) (line *HotfixLine, err error) {
	if tip == "" {
		return nil, nil // nobody has seen yet what runs there
	}
	base, own, err := t.repo.offLine(tip, ref)
	if err != nil || base == "" || len(own) == 0 {
		return nil, err
	}
	var rep hotfixReport
	if err := t.repo.readReport(protocol.Hotfixes+stage, &rep); err != nil {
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
		if fix.Later, fix.Attested, err = t.repo.hotfixTerms(ref, stage, c.SHA, fix.Skipped); err != nil {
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
func (t *Trib) hotfixLine(ref, stage string, q *Queue) (*HotfixLine, error) {
	tip, err := t.repo.hotfixTip(stage)
	if err != nil || tip == "" {
		return nil, err
	}
	line, err := t.hotfixes(ref, stage, tip)
	if err != nil {
		return nil, err
	}
	branch := hotfixBranch(stage)
	if asked, err := t.repo.markers(branch); err != nil {
		return nil, err
	} else if len(asked) > 0 {
		theirs, err := t.repo.queue(branch, tip)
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

// hotfixTerms says which checks a hotfix landed without because of the rules, and what
// was answered for it.
func (r Repo) hotfixTerms(ref, stage, commit string, skipped []string) (later []string, a *Attestation, err error) {
	message, err := r.git("log", "-1", "--format=%B", commit)
	if err != nil {
		return nil, nil, err
	}
	a = readAttestation(message)
	rules, err := r.hotfixRules(ref, stage, commit)
	if err != nil || !rules.limited {
		return nil, a, err
	}
	config, err := r.config(commit)
	if err != nil {
		return nil, a, nil // whoever wants to promote it hears of that
	}
	if later, err = rules.later(config, skipped); err != nil {
		return nil, a, nil
	}
	return later, a, nil
}

// startsOver says which hotfixes are on their way to a stage and would have to be checked
// again if it got a commit now, because they go on top of what it runs.
func (t *Trib) startsOver(ref, stage, to string) ([]string, error) {
	said := []string{}
	line, err := t.hotfixLine(ref, stage, nil)
	if err != nil || line == nil {
		return said, err
	}
	for _, r := range line.Requests {
		if r.State == QueueStateChecking {
			said = append(said, fmt.Sprintf("A hotfix is being checked on top of what %s runs now: %s (%s). If you promote %s first, it has to start over on top of that.", stage, r.Title, r.Branch, short(to)))
		}
	}
	return said, nil
}

// SkippedResults says how the checks that it landed without did afterwards.
func (f Hotfix) SkippedResults() string {
	by := map[CheckState][]string{}
	for _, c := range f.Checks {
		by[c.State] = append(by[c.State], c.Name)
	}
	var said strings.Builder
	for _, state := range []CheckState{CheckStateFailed, CheckStatePassed} {
		if len(by[state]) > 0 {
			fmt.Fprintf(&said, "; %s %s since", strings.Join(by[state], ", "), state)
		}
	}
	return said.String()
}

// hotfixLines returns the hotfixes of each stage that has some. Work that is on its way there
// isn't on its way to the branch, so this takes it out of the queue's branches.
func (t *Trib) hotfixLines(ref string, config *Config, q *Queue) (map[string]*HotfixLine, error) {
	lines := map[string]*HotfixLine{}
	for _, stage := range config.Stages[1:] {
		if stage.Environment == "" {
			continue
		}
		line, err := t.hotfixLine(ref, stage.Name, q)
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
func (m *Manifest) lookAtHotfixes(brought, removed []Change) {
	if m.Hotfix {
		m.Look = append(m.Look, "This is a hotfix, so it hasn't been through "+m.After+".")
	}
	for _, f := range m.Hotfixes {
		name := fmt.Sprintf("the hotfix %s (%s)", short(f.SHA), f.Title)
		isFix := func(c Change) bool { return c.SHA == f.SHA }
		in := m.Hotfix && slices.ContainsFunc(brought, isFix)
		switch {
		case slices.ContainsFunc(removed, isFix):
			m.Look = append(m.Look, "It takes away "+name+".")
		case in && len(f.Skipped) > 0:
			m.Look = append(m.Look, fmt.Sprintf("%s skipped %s: %s%s.", strings.ToUpper(name[:1])+name[1:], strings.Join(f.Skipped, ", "), f.Why, f.SkippedResults()))
		case in && len(f.Later) > 0:
			m.Look = append(m.Look, fmt.Sprintf("%s didn't have to wait for %s%s.", strings.ToUpper(name[:1])+name[1:], strings.Join(f.Later, ", "), f.SkippedResults()))
		case !m.Hotfix && f.How == "matched":
			m.Look = append(m.Look, fmt.Sprintf("Instead of %s, it has %s, which says that it takes its place.", name, short(f.In)))
		}
		if in && f.Attested != nil {
			for _, said := range f.Attested.Answers {
				m.Look = append(m.Look, fmt.Sprintf("%s Answer by %s, for %s: %s", said.Question, f.Attested.by(), short(f.SHA), said.Answer))
			}
		}
	}
}
