package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonnii/trib/adapter"
)

func TestLanding(t *testing.T) {
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	rest := `"version":1,"repository":"github.com/o/r","base":{"branch":"main","sha":"` + c + `"},"members":[{"branch":"bottom","sha":"` + a + `","pr":1,"base":"main"},{"branch":"top","sha":"` + b + `","pr":2,"base":"bottom"}]`
	made := `"consolidation":{"branch":"all","sha":"` + c + `","pr":3,"url":"u"}`
	executable = filepath.Join(t.TempDir(), "stackit")
	t.Cleanup(func() { executable = "stackit" })
	script := `#!/bin/sh
case "$*" in
"merge ship --prepare-only --branch top --dry-run --no-interactive --json") echo '{"state":"planned",` + rest + `}' ;;
"merge ship --prepare-only --branch top --yes --no-interactive --json") echo '{"state":"prepared","warnings":["careful"],` + rest + `,` + made + `}' ;;
"merge finalize --pr 3 --head ` + c + ` --yes --no-interactive --json") echo '{"version":1,"state":"finalized",` + made + `}' ;;
"merge abort --pr 3 --head ` + c + ` --yes --no-interactive --json") echo '{"version":1,"state":"error","message":"it is busy"}'; exit 1 ;;
*) echo "unexpected: $*" >&2; exit 2 ;;
esac
`
	if err := os.WriteFile(executable, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	req := adapter.PrepareRequest{Target: "main", Branch: "top"}
	plan, err := prepare(ctx, req)
	if err != nil || !plan.Combines || plan.Combined != nil || len(plan.Members) != 2 || plan.Members[1] != (adapter.StackMember{Branch: "top", Commit: b, Into: "bottom", Number: 2, URL: "https://github.com/o/r/pull/2"}) {
		t.Fatalf("%+v, %v", plan, err)
	}
	req.Plan = &plan
	ready, err := prepare(ctx, req)
	if err != nil || ready.Combined == nil || *ready.Combined != (adapter.StackMember{Branch: "all", Commit: c, Into: "main", Number: 3, URL: "u"}) || len(ready.Notes) != 1 {
		t.Fatalf("%+v, %v", ready, err)
	}
	if done, err := finish(ctx, adapter.FinishRequest{Landed: true, Plan: ready}); err != nil || !done.Done {
		t.Errorf("%+v, %v", done, err)
	}
	if _, err := finish(ctx, adapter.FinishRequest{Plan: ready}); err == nil || err.Error() != "stackit: it is busy" {
		t.Errorf("abort: %v", err)
	}
	req.Target = "release"
	if _, err := prepare(ctx, req); err == nil || !strings.Contains(err.Error(), "not on release") {
		t.Errorf("other target: %v", err)
	}
}
