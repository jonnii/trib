package engine

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jonnii/trib/internal/protocol"
)

// hotfixes returns the hotfixes that a stage runs or that wait to go there, as far as the
// commit from which they are counted has them. It returns nil if there are none.
func (t *Trib) hotfixes(ref, stage, tip string) (line *HotfixLine, err error) {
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

// WriteStatus prints how the hotfixes are doing.
func (h *HotfixLine) WriteStatus(out io.Writer, stage string) {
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
	by := map[CheckState][]string{}
	for _, c := range f.Checks {
		by[c.State] = append(by[c.State], c.Name)
	}
	said := ""
	for _, state := range []CheckState{CheckStateFailed, CheckStatePassed} {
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
