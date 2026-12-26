package engine

import (
	"testing"
	"time"
)

func TestManifestSuccessfulRun(t *testing.T) {
	h := manifestHistory{runs: make(map[stageRun]*Timing), reports: make(map[string]Report)}
	good := CheckTime{Name: "build", State: CheckStatePassed}
	bad := CheckTime{Name: "lint", State: CheckStateFailed}
	rep := Report{Timings: []Timing{
		{Commit: "a", Checks: []CheckTime{good, bad}},
		{Commit: "a", Checks: []CheckTime{good}},
		{Commit: "a", Checks: []CheckTime{good}},
		{Commit: "b", Checks: []CheckTime{bad}},
	}}
	h.record("test", rep)
	if len(h.runs) != 1 || h.runs[stageRun{"test", "a"}] != &rep.Timings[1] {
		t.Fatalf("successful runs: %v", h.runs)
	}
}

func TestManifestProofPrecedence(t *testing.T) {
	now := time.Now()
	run := &Timing{Time: now, Checks: []CheckTime{{Name: "build", State: CheckStatePassed}}}
	e := stageEvidence{commit: "target", latest: "newer", verdict: VerificationSuperseded, run: run, skipped: []string{"build", "lint"}}
	if got := e.check("build"); got != (Proof{Name: "build", By: ProofRun, Commit: "target", Time: &run.Time}) {
		t.Fatal(got)
	}
	if got := e.check("lint"); got != (Proof{Name: "lint", By: ProofLater, Commit: "newer"}) {
		t.Fatal(got)
	}
	if got := e.environment("staging"); got != (Proof{Name: "staging", By: ProofLater, Commit: "newer"}) {
		t.Fatal(got)
	}

	e.verdict = VerificationVerified
	if got := e.environment("staging"); got != (Proof{Name: "staging", By: ProofRun, Commit: "target", Time: &run.Time}) {
		t.Fatal(got)
	}
	if got := e.check("lint"); got != (Proof{Name: "lint", By: ProofRun, Commit: "target"}) {
		t.Fatal(got)
	}

	e.verdict = VerificationUnverified
	if got := e.environment("staging"); got.By != ProofNone {
		t.Fatal(got)
	}
	e.hotfix = &hotfixRun{Ended: &now, Checks: []CheckStatus{{Name: "lint", State: CheckStateFailed}}}
	if got := e.check("lint"); got.By != ProofSkipped {
		t.Fatal(got)
	}
	e.hotfix.Checks[0].State = CheckStatePassed
	if got := e.check("lint"); got != (Proof{Name: "lint", By: ProofRun, Commit: "target", Time: &now}) {
		t.Fatal(got)
	}
	if got := e.check("other"); got.By != ProofNone {
		t.Fatal(got)
	}
}
