package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/config"
)

// ProvenCheck is what is known about one check of one commit.
type ProvenCheck struct {
	Stage   string
	Check   string
	Command string
	Key     EvidenceKey
	// By is commit, land, run or none, as in a Proof.
	By ProofKind
	// In is the commit whose message has the evidence. For a run it is the checked one.
	In     string
	Time   time.Time // when the evidence was written, or zero if nobody knows
	Failed int       // how often it failed before that, on the same files
	On     Platform  // where it passed, if the evidence says
}

// Proven is all that is known about the checks of a commit, stage by stage.
type Proven struct {
	Commit string
	Title  string
	Config string // the blob of trib.yaml in it
	Checks []ProvenCheck
}

// Prove says which checks passed on a commit, by what it had to pass then. Unlike a manifest it
// is only about this commit, so a pass of a later one doesn't count, and neither does a pass
// that was disproved.
func (t *Trib) Prove(ctx context.Context, branch, commit string) (*Proven, error) {
	if _, _, err := t.sync(ctx, branch); err != nil {
		return nil, err
	}
	sha, err := t.repo.commit(commit)
	if err != nil {
		return nil, fmt.Errorf("there is no commit %s here", commit)
	}
	asked, err := t.repo.config(sha)
	if err != nil {
		return nil, err
	}
	p := &Proven{Commit: sha}
	if p.Config, err = t.repo.git("rev-parse", "--verify", sha+":"+config.File); err != nil {
		return nil, err
	}
	past, err := t.repo.past(sha)
	if err != nil {
		return nil, err
	}
	if len(past) > 0 {
		p.Title, _, _ = strings.Cut(past[0].message, "\n")
	}
	found, _, err := t.evidenceBeyond(sha, branch)
	if err != nil {
		return nil, err
	}
	history, err := t.repo.manifestHistory(asked, Stage{})
	if err != nil {
		return nil, err
	}
	for _, s := range asked.Stages {
		passes, err := t.repo.stagePasses(s)
		if err != nil {
			return nil, err
		}
		checks, err := t.planChecks(asked, s, sha, found)
		if err != nil {
			return nil, err
		}
		verified, run := passes.verified(sha), history.runs[stageRun{s.Name, sha}]
		for _, c := range checks {
			it := ProvenCheck{Stage: s.Name, Check: c.name, Command: c.Command(), Key: c.key, By: ProofNone}
			ran := run != nil && slices.ContainsFunc(run.Checks, func(r CheckTime) bool { return r.Name == c.name })
			switch {
			case c.evidence != "":
				if it.By, err = history.origin(t.repo, c.evidence); err != nil {
					return nil, err
				}
				it.In = c.evidence
				it.read(past)
			case t.disproved(s.Name, c.key):
			case verified || ran && s.Environment == "":
				it.By, it.In = ProofRun, sha
				if ran {
					it.Time = run.Time
				}
			}
			p.Checks = append(p.Checks, it)
		}
	}
	return p, nil
}

// read adds what the commit with the evidence says about it.
func (c *ProvenCheck) read(past []*pastCommit) {
	for _, in := range past {
		if in.sha != c.In {
			continue
		}
		c.Time = in.when
		for _, e := range in.proofs {
			if e.key == c.Key {
				c.Failed, c.On = e.failed, e.on
				return
			}
		}
	}
}
