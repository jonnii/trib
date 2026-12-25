package engine

import (
	"slices"

	"github.com/jonnii/trib/internal/protocol"
)

// One manifest uses the same reports for its proofs and warnings. Passes
// are read on demand because older commits can have different stages.
type manifestHistory struct {
	ref     string                 // the main branch
	line    []string               // first-parent history, newest first
	found   map[EvidenceKey]string // evidence by check key at the tip under consideration
	reports map[string]Report
	runs    map[stageRun]*Timing
	passes  map[string]stagePasses
	origins map[string]ProofKind
}

type stageRun struct{ stage, commit string }

func (r Repo) manifestHistory(config *Config, until Stage) (*manifestHistory, error) {
	h := &manifestHistory{
		reports: make(map[string]Report),
		runs:    make(map[stageRun]*Timing),
		passes:  make(map[string]stagePasses),
		origins: make(map[string]ProofKind),
	}
	for _, stage := range config.Stages {
		rep, err := r.report(stage.Name)
		if err != nil {
			return nil, err
		}
		h.record(stage.Name, rep)
		if stage.Name == until.Name {
			break
		}
	}
	return h, nil
}

func (h *manifestHistory) record(stage string, rep Report) {
	h.reports[stage] = rep
	// Reports are newest first. A partially failed run can't prove any check.
	for i := range rep.Timings {
		run := &rep.Timings[i]
		key := stageRun{stage, run.Commit}
		if h.runs[key] == nil && !slices.ContainsFunc(run.Checks, func(c CheckTime) bool { return c.State != CheckStatePassed }) {
			h.runs[key] = run
		}
	}
}

// A commit can provide evidence for many changes and checks. Ask Git once.
func (h *manifestHistory) origin(r Repo, commit string) (ProofKind, error) {
	if kind, ok := h.origins[commit]; ok {
		return kind, nil
	}
	out, err := r.git("log", "-1", "--format="+trailers(landedTrailer), commit)
	if err != nil {
		return "", err
	}
	kind := ProofCommit
	if out != "" {
		kind = ProofLand
	}
	h.origins[commit] = kind
	return kind, nil
}

// hotfixProofs says how a hotfix got through the checks that its rules have with other
// parameters than the stages, and which checks could wait. There is nothing to say about others.
func (t *Trib) hotfixProofs(config *Config, until Stage, commit string, skipped []string, history *manifestHistory) (proofs []Proof, later []string, err error) {
	proofs = []Proof{}
	if _, own, err := t.repo.offLine(commit, history.ref); err != nil || len(own) == 0 {
		return proofs, nil, err
	}
	rules, err := t.repo.hotfixRules(history.ref, until.Name, commit)
	if err != nil || !rules.limited {
		return proofs, nil, err
	}
	needed, err := rules.before(config, skipped)
	if err != nil {
		return proofs, nil, nil // that refuses the promotion
	}
	if later, err = rules.later(config, skipped); err != nil {
		return nil, nil, err
	}
	checks, err := t.planChecks(config, needed, commit, history.found)
	if err != nil {
		return nil, nil, err
	}
	for i, c := range checks {
		if c.evidence == "" || !slices.Contains(later, c.name) {
			continue // the stages say the same, or it isn't proven at all
		}
		by, err := history.origin(t.repo, c.evidence)
		if err != nil {
			return nil, nil, err
		}
		proofs = append(proofs, Proof{Name: needed.Uses[i].String(), By: by, Commit: c.evidence})
	}
	return proofs, later, nil
}

// proofs says how a commit got through the stages before one.
func (t *Trib) proofs(config *Config, until Stage, commit string, history *manifestHistory) ([]Proof, error) {
	skipped, _, err := t.repo.skips(commit)
	if err != nil {
		return nil, err
	}
	// What a hotfix needed isn't always what a stage asks for, so that comes first.
	proofs, later, err := t.hotfixProofs(config, until, commit, skipped, history)
	if err != nil {
		return nil, err
	}
	skipped = append(slices.Clone(skipped), later...)
	var since hotfixReport
	if len(skipped) > 0 {
		if err := t.repo.readReport(protocol.Hotfixes+until.Name, &since); err != nil {
			return nil, err
		}
	}
	for _, s := range config.Stages {
		if s.Name == until.Name {
			break
		}
		passes, ok := history.passes[s.Name]
		if !ok {
			var err error
			passes, err = t.repo.stagePasses(s)
			if err != nil {
				return nil, err
			}
			history.passes[s.Name] = passes
		}
		e := stageEvidence{
			commit: commit, latest: passes.latest, verdict: passes.verdict(history.line, commit),
			run: history.runs[stageRun{s.Name, commit}], skipped: skipped, hotfix: since.run(commit),
		}
		if s.Environment != "" {
			proofs = append(proofs, e.environment(s.Name))
			continue
		}
		checks, err := t.planChecks(config, s, commit, history.found)
		if err != nil {
			return nil, err
		}
		for _, c := range checks {
			if c.evidence != "" {
				by, err := history.origin(t.repo, c.evidence)
				if err != nil {
					return nil, err
				}
				proofs = append(proofs, Proof{Name: c.name, By: by, Commit: c.evidence})
			} else {
				proofs = append(proofs, e.check(c.name))
			}
		}
	}
	return proofs, nil
}
