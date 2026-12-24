package engine

import "slices"

// Verification is the preceding stage's verdict on a promotion candidate.
type Verification string

const (
	VerificationVerified   Verification = "verified"
	VerificationSuperseded Verification = "superseded"
	VerificationUnverified Verification = "unverified"
	VerificationHotfix     Verification = "hotfix"
)

// ProofKind identifies how a manifest can account for a check.
type ProofKind string

const (
	ProofCommit  ProofKind = "commit"
	ProofLand    ProofKind = "land"
	ProofRun     ProofKind = "run"
	ProofLater   ProofKind = "later"
	ProofSkipped ProofKind = "skipped"
	ProofNone    ProofKind = "none"
)

// stageEvidence combines what was recorded for one commit and stage.
// Environment stages require a recorded pass even when timing data exists.
type stageEvidence struct {
	commit, latest string
	verdict        Verification
	run            *Timing
	skipped        []string
	hotfix         *hotfixRun
}

func (e stageEvidence) pass(name string) Proof {
	switch e.verdict {
	case VerificationVerified:
		return Proof{Name: name, By: ProofRun, Commit: e.commit}
	case VerificationSuperseded:
		return Proof{Name: name, By: ProofLater, Commit: e.latest}
	case VerificationUnverified, VerificationHotfix:
		// No recorded stage pass.
	}
	return Proof{Name: name, By: ProofNone}
}

func (e stageEvidence) environment(name string) Proof {
	p := e.pass(name)
	if p.By == ProofRun && e.run != nil {
		p.Time = &e.run.Time
	}
	return p
}

func (e stageEvidence) check(name string) Proof {
	if e.run != nil && slices.ContainsFunc(e.run.Checks, func(r CheckTime) bool { return r.Name == name }) {
		return Proof{Name: name, By: ProofRun, Commit: e.commit, Time: &e.run.Time}
	}
	p := e.pass(name)
	if p.By != ProofNone || !slices.Contains(e.skipped, name) {
		return p
	}
	if e.hotfix != nil && slices.ContainsFunc(e.hotfix.Checks, func(r CheckStatus) bool { return r.Name == name && r.State == CheckStatePassed }) {
		return Proof{Name: name, By: ProofRun, Commit: e.commit, Time: e.hotfix.Ended}
	}
	return Proof{Name: name, By: ProofSkipped}
}
