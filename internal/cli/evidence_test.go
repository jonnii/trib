package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

var provenCommit = &engine.Proven{
	Commit: "1234567890123456789012345678901234567890", Title: "a", Config: "abcdef",
	Checks: []engine.ProvenCheck{
		{Stage: "fast", Check: "test", Command: "go test ./... && true", Key: "k", By: engine.ProofLand, In: "0987654321", Time: time.Unix(0, 0), Failed: 2, On: "linux/amd64"},
		{Stage: "soak", Check: "soak", Command: "soak", Key: "l", By: engine.ProofNone},
	},
}

// The format is somebody else's, so this has all of it.
func TestStatements(t *testing.T) {
	var out, aside strings.Builder
	if err := writeStatements(&out, &aside, provenCommit); err != nil {
		t.Fatal(err)
	}
	const want = `{"_type":"https://in-toto.io/Statement/v1",` +
		`"subject":[{"digest":{"gitCommit":"1234567890123456789012345678901234567890"}}],` +
		`"predicateType":"https://in-toto.io/attestation/test-result/v0.1",` +
		`"predicate":{"result":"PASSED","configuration":[{"name":"trib.yaml","digest":{"gitBlob":"abcdef"},` +
		`"annotations":{"stage":"fast","check":"test","command":"go test ./... && true","evidenceKey":"k",` +
		`"passedIn":"land","recordedIn":"0987654321","time":"1970-01-01T00:00:00Z","failedBefore":2,"platform":"linux/amd64"}}],"passedTests":["test"]}}` + "\n"
	if out.String() != want || !json.Valid([]byte(out.String())) {
		t.Errorf("got %s", out.String())
	}
	if !strings.HasSuffix(aside.String(), ": soak/soak\n") {
		t.Errorf("says %q", aside.String())
	}
}

func TestEvidence(t *testing.T) {
	var out strings.Builder
	if err := writeEvidence(&out, provenCommit); err != nil {
		t.Fatal(err)
	}
	const want = "12345678 a\n\nfast\n  test  passed before landing, as 09876543 says, on linux/amd64, after failing 2 times on the same files\n" +
		"\nsoak\n  soak  nothing says that it passed\n"
	if out.String() != want {
		t.Errorf("got %q", out.String())
	}
}
