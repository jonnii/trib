package engine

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
