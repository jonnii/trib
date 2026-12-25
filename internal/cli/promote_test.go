package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
)

func TestPromotionPreview(t *testing.T) {
	m := &engine.Manifest{
		Stage: "production", After: "staging", From: "aaaaaaaaa", To: engine.Commit{SHA: "bbbbbbbbb", Title: "start it otherwise"},
		Verification: "verified", Files: 1, Added: 1,
		Proof:   []engine.Proof{{Name: "good", By: "run"}, {Name: "staging", By: "run"}},
		Look:    []string{"It changes deploy/start."},
		Changes: []engine.Change{{SHA: "bbbbbbbbb", Title: "start it otherwise", Made: []string{"Ada", "Robot"}, Files: []string{"deploy/start"}, Added: 1, Proof: []engine.Proof{{Name: "good", By: "run"}}}},
	}
	p := &engine.PromotionPreview{Manifest: m, Shared: true}
	var out bytes.Buffer
	if err := writePromotionPreview(&out, p, nil); err != nil {
		t.Fatal(err)
	}
	const want = `production would go from aaaaaaaa to bbbbbbbb start it otherwise
  1 change, 1 file, +1 -0
  bbbbbbbb on staging: verified
  good, staging passed

worth a look:
  It changes deploy/start.

it would bring:
  bbbbbbbb start it otherwise
           Ada with Robot, 1 file, +1 -0
           good passed

to do it:
  trib promote -from aaaaaaaa production bbbbbbbb
to see every line:
  git diff aaaaaaaa bbbbbbbb
`
	if got := out.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	out.Reset()
	m.Changes[0].Had = true
	writeManifest(&out, m)
	if !strings.Contains(out.String(), "ran there already as a hotfix") {
		t.Errorf("missing hotfix note: %s", out.String())
	}
	m.Changes[0].Had = false
	out.Reset()
	m.Refused = "it lacks the hotfix"
	if err := writePromotionPreview(&out, p, nil); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if why, brings := strings.Index(got, "it can't be promoted: it lacks the hotfix"), strings.Index(got, "it would bring:"); why < 0 || brings < why || strings.Contains(got, "trib promote -from") {
		t.Errorf("refusal: %s", got)
	}
	out.Reset()
	m.Refused = ""
	m.Back = true
	p.DeployError = errors.New("no adapter")
	last := &engine.Promotion{State: engine.PromotionStateDone, Commit: "aaaaaaaaa"}
	if err := writePromotionPreview(&out, p, last); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"production would go back from aaaaaaaa to bbbbbbbb", "it would take away:\n  bbbbbbbb", "last time: deployed aaaaaaaa", "deploy bbbbbbbb your usual way"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	r, w := io.Pipe()
	r.Close()
	defer w.Close()
	if err := writePromotionPreview(w, p, nil); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write error = %v", err)
	}
}

func TestBriefProofs(t *testing.T) {
	proofs := []engine.Proof{
		{Name: "build", By: "commit"}, {Name: "lint", By: "land"}, {Name: "vet", By: "commit"},
		{Name: "fast", By: "later", Commit: "0123456789"}, {Name: "slow", By: "skipped"}, {Name: "test", By: "none"}, {Name: "old", By: "future"},
	}
	if got, want := brief(proofs), "build, vet passed before committing; lint passed before landing; fast passed later, on 01234567; slow skipped; test, old not proven"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
