package main

import (
	"context"
	"crypto/sha256"
	"fmt"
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

// Another machine only has the number of the pull request, which can be closed already.
func TestWhatIsInAPullRequestMadeEarlier(t *testing.T) {
	remote := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := git(context.Background(), "", append([]string{"-C", remote, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	run("init", "-q")
	run("commit", "-q", "--allow-empty", "-m", "start")
	member := strings.Repeat("a", 40)
	members := `"members":[{"branch":"bottom","sha":"` + member + `","pr":1,"base":"main"}]`
	record := `{"version":1,"repository":"github.com/o/r","base":{"branch":"main","sha":"` + run("rev-parse", "HEAD") + `"},` + members + `}`
	sha := run("commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "Land it\n\nStackit-Preparation: "+record)
	run("update-ref", "refs/pull/3/head", sha)
	run("update-ref", "refs/pull/4/head", "HEAD")
	t.Chdir(t.TempDir())
	if _, err := git(context.Background(), "", "init", "-q"); err != nil {
		t.Fatal(err)
	}
	ask := adapter.PrepareRequest{Remote: remote, Target: "main", Number: 3}
	plan, err := prepare(context.Background(), ask)
	if err != nil {
		t.Fatal(err)
	}
	// Stackit names the branch after its record, without the commit of the base.
	named := sha256.Sum256([]byte(`{"version":1,"repository":"github.com/o/r","base":{"branch":"main","sha":""},` + members + `}`))
	want := adapter.StackMember{Branch: fmt.Sprintf("stack-merge-external-%x", named), Commit: sha, Into: "main", Number: 3, URL: "https://github.com/o/r/pull/3"}
	if !plan.Combines || plan.Combined == nil || *plan.Combined != want {
		t.Errorf("combined = %+v, want %+v", plan.Combined, want)
	}
	if len(plan.Members) != 1 || plan.Members[0] != (adapter.StackMember{Branch: "bottom", Commit: member, Into: "main", Number: 1, URL: "https://github.com/o/r/pull/1"}) {
		t.Errorf("members = %+v", plan.Members)
	}
	for number, why := range map[int]string{4: "wasn't made by Stackit", 5: "has no refs/pull/5/head"} {
		ask.Number = number
		if _, err := prepare(context.Background(), ask); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("#%d: %v", number, err)
		}
	}
}
