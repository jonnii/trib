package cli

import (
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
)

func TestHotfixStatus(t *testing.T) {
	var out strings.Builder
	writeHotfixStatus(&out, "prod", "123456789", nil)
	if got := out.String(); got != "prod runs 12345678, which has no hotfixes\nto start one:\n  trib hotfix prod fix/something\n" {
		t.Fatal(got)
	}
	out.Reset()
	line := &engine.HotfixLine{Base: "123456789", Merge: &engine.Request{Why: "main needs it before the next promotion"}, Fixes: []engine.Hotfix{
		{Commit: engine.Commit{SHA: "abc", Title: "repair"}, Live: true, Skipped: []string{"slow"}, Why: "urgent", Checks: []engine.CheckStatus{{Name: "slow", State: "passed"}}},
	}}
	writeHotfixStatus(&out, "prod", "abc", line)
	if got := out.String(); got != `hotfixes for prod, on top of 12345678
  hotfix abc repair
           it is on prod; main needs it before the next promotion
           skipped slow: urgent; slow passed since
` {
		t.Fatal(got)
	}
}
