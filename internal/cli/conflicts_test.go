package cli

import (
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
)

func TestWriteConflicts(t *testing.T) {
	p := &engine.ConflictPreview{Head: "123456789", Restack: "base", Against: []engine.ConflictComparison{
		{Branch: "main", SHA: "abc", State: "target", Shared: []string{"shared"}},
		{Branch: "topic", SHA: "def", State: "queued", Conflicts: []string{"two\nlines"}},
		{Branch: "other", SHA: "fed", State: "active", Unrelated: true},
	}}
	render := func(asJSON bool) string {
		t.Helper()
		var out strings.Builder
		if err := writeConflicts(&out, p, asJSON); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	const wantJSON = `{"restack":"base","head":"123456789","against":[{"branch":"main","sha":"abc","state":"target","shared":["shared"]},{"branch":"topic","sha":"def","state":"queued","conflicts":["two\nlines"]},{"branch":"other","sha":"fed","state":"active","unrelated":true}]}`
	if got := render(true); got != wantJSON+"\n" {
		t.Fatal(got)
	}
	const want = `Compared committed HEAD 12345678 with 3 tips, including main.
Parent base changed. Restack with your stacking tool and check again before submitting.
shared with main (target), merges cleanly in "shared"
conflict with topic (queued) in "two\nlines"
other shares no history with HEAD. Skipped.
Coordinate with the other branches before landing. Check again when the target changes.
`
	if got := render(false); got != want {
		t.Fatal(got)
	}
	p.Against = p.Against[:1]
	if got := render(false); !strings.Contains(got, "No conflicts") {
		t.Fatal(got)
	}
	p.Against[0].Conflicts = []string{"file"}
	if got := render(false); !strings.Contains(got, "Resolve conflicts with the target") {
		t.Fatal(got)
	}
}
