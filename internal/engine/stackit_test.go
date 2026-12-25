package engine

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

// Exercise the actual Stackit metadata and rebase behavior without opening
// pull requests. Both clones and their bare remote live under t.TempDir().
func TestStackitProgressiveLanding(t *testing.T) {
	if _, err := exec.LookPath("stackit"); err != nil {
		t.Skip("stackit is not on PATH")
	}
	buildAdapter(t, "trib-stacks-stackit", "trib-stacks-progressive")
	a, b := stackedOn(t, "progressive")
	home := t.TempDir()
	stackit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "stackit", append(args, "--no-interactive")...)
		cmd.Dir = a.repo.Dir
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stackit %v: %v\n%s", args, err, out)
		}
	}
	stackit("init", "--trunk", "main")
	stackit("create", "base")
	a.write("base", "")
	if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "add base"}); err != nil {
		t.Fatal(err)
	}
	stackit("create", "middle")
	a.write("broken", "")
	a.git("commit", "-qm", "broken middle")
	stackit("create", "top")
	a.write("child", "")
	a.git("commit", "-qm", "add child")
	// Publish the metadata refs that stackit submit would push to GitHub.
	const metadata = "+refs/stackit/metadata/*:refs/stackit/metadata/*"
	a.git("push", "-q", "origin", "base", "middle", "top", metadata)
	a.handOver()
	b.mustTick()
	a.wantState("held", "Run trib land on middle")
	a.handOverBranch("middle")
	b.mustTick()
	a.wantLanded("")
	a.handOverBranch("base")
	// The watcher first tries the whole stack, then splits the failed
	// batch. Keep its suspects across rounds, as Watch does.
	l := &lander{Trib: b.Trib, branch: "main"}
	step := func() {
		t.Helper()
		ref, _, err := l.sync(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		if err := l.nextSettled(t.Context(), ref); err != nil {
			t.Fatal(err)
		}
	}
	step()
	a.wantLanded("")
	runs := a.runs()
	step()
	a.wantLanded("base")
	if a.runs() != runs {
		t.Fatal("landing reran the verified base check")
	}
	step()
	a.wantLanded("base")
	if r := a.queued().Requests; len(r) != 2 || r[0].State != "returned" || r[1].BlockedBy != "middle" {
		t.Fatalf("failed middle = %+v", r)
	}
	a.git("switch", "-q", "middle")
	a.git("rm", "-q", "broken")
	a.write("fixed", "")
	a.git("commit", "-q", "--amend", "-m", "fix middle")
	a.git("push", "-q", "--force-with-lease", "origin", "middle")
	a.handOver()
	b.mustTick()
	a.wantLanded("base middle")
	if r := a.queued().Requests; len(r) != 1 || !r[0].Restack {
		t.Fatalf("stale child = %+v", r)
	}
	stackit("restack")
	a.git("switch", "-q", "top")
	a.git("merge-base", "--is-ancestor", "middle", "top")
	a.git("push", "-q", "--force-with-lease", "origin", "top")
	a.git("push", "-q", "origin", metadata)
	b.mustTick()
	a.wantLanded("base middle")
	a.handOver()
	b.mustTick()
	a.wantLanded("base middle top")
	if got := a.git("ls-tree", "--name-only", a.remoteMain()); got != "base\nchild\nfixed\ntrib.yaml" {
		t.Fatalf("landed files = %q", got)
	}
}
