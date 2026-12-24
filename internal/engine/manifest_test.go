package engine

import (
	"encoding/json"
	"testing"
)

func TestManifestVocabulary(t *testing.T) {
	for _, tc := range []struct {
		values any
		want   string
	}{
		{[]Verification{VerificationVerified, VerificationSuperseded, VerificationUnverified, VerificationHotfix}, `["verified","superseded","unverified","hotfix"]`},
		{[]ProofKind{ProofCommit, ProofLand, ProofRun, ProofLater, ProofSkipped, ProofNone}, `["commit","land","run","later","skipped","none"]`},
	} {
		if got, err := json.Marshal(tc.values); err != nil || string(got) != tc.want {
			t.Errorf("%T: got %s, %v; want %s", tc.values, got, err, tc.want)
		}
	}
}
