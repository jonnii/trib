package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// explained is what trib explain -json says on this machine.
func (f *fixture) explained() []Break {
	f.t.Helper()
	f.out.Reset()
	if err := f.Explain(context.Background(), "main", "", true); err != nil {
		f.t.Fatal(err)
	}
	var e Explanation
	if err := json.Unmarshal(f.out.Bytes(), &e); err != nil {
		f.t.Fatal(err)
	}
	return e.Breaks
}

// reproduces runs what a break says leads to it, and expects the last command to fail.
func (f *fixture) reproduces(b Break) {
	f.t.Helper()
	for i, command := range b.Reproduce {
		cmd := exec.Command("sh", "-c", command)
		cmd.Dir = f.repo.Dir
		out, err := cmd.CombinedOutput()
		if last := i == len(b.Reproduce)-1; last != (err != nil) {
			f.t.Fatalf("%s: %v\n%s", command, err, out)
		}
	}
}

const talks = "checks:\n  good: echo ran >> LOG; if test -e broken; then echo it is broken; exit 1; fi\nstages:\n  - name: fast\n    checks: [good]\n"

func TestExplainABrokenBranch(t *testing.T) {
	a, b := healing(t, talks, "x", "broken", "y")
	b.reverts = false
	if got := b.explained(); len(got) != 0 {
		t.Errorf("explained %+v before the check ran", got)
	}
	stop := b.watch()
	eventually(t, "the culprit is found", func() bool { s := a.see().Searches; return len(s) == 1 && s[0].Culprit != "" })
	stop()
	got := a.explained()
	if len(got) != 1 || got[0].Kind != "broken" || got[0].Commit != a.git("rev-parse", "main") || got[0].Title != "add y" ||
		len(got[0].Suspects) != 3 || got[0].Suspects[1].Title != "add broken" || !strings.Contains(got[0].Output, "it is broken") ||
		len(got[0].Checks) != 1 || !strings.Contains(got[0].Checks[0].Command, "echo it is broken") ||
		len(got[0].Found) != 1 || !strings.Contains(got[0].Found[0], "broken by") {
		t.Fatalf("explained %+v", got)
	}
	a.reproduces(got[0])
	a.out.Reset()
	if err := a.Explain(context.Background(), "main", "", false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BROKEN: ", "good failed on origin/main", "add broken (t)", "    it is broken\n", "git switch -c mend-"} {
		if !strings.Contains(a.out.String(), want) {
			t.Errorf("no %q in:\n%s", want, a.out)
		}
	}
}

func TestExplainWhatWasReverted(t *testing.T) {
	a, b := healing(t, talks)
	a.work("work", "broken", "")
	a.git("switch", "-q", "main")
	a.git("merge", "-q", "--no-ff", "--no-edit", "work")
	a.git("push", "-q", "origin", "main")
	culprit := a.git("rev-parse", "main")
	stop := b.watch()
	defer stop()
	eventually(t, "main is mended", func() bool { return a.files() == "trib.yaml" && b.verified("fast") })
	var got []Break
	eventually(t, "the outage is over", func() bool { got = a.explained(); return len(got) == 1 && got[0].Kind == "taken-out" })
	if got[0].Commit != culprit || !strings.Contains(got[0].Output, "it is broken") || !strings.Contains(got[0].Why, "it broke good, so trib reverted it") {
		t.Errorf("explained %+v", got)
	}
	a.reproduces(got[0])
	a.git("rm", "-q", "broken")
	a.write("mended", "")
	a.git("commit", "-q", "-m", "mend it")
	if err := a.land(); err != nil {
		t.Fatal(err)
	}
	if got := a.explained(); len(got) != 0 {
		t.Errorf("still explains %+v", got)
	}
}

func TestExplainWhatStaysInQuarantine(t *testing.T) {
	a, b := quarantining(t, talks, "x", "broken", "y")
	culprit := a.git("rev-parse", "main~1")
	a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
	a.waiting("one", "one")
	stop := b.watch()
	defer stop()
	eventually(t, "the quarantine is over", func() bool { return a.files() == "one trib.yaml x y" && b.verified("fast") && a.quarantineOver() })
	var got []Break
	eventually(t, "it is explained", func() bool { got = a.explained(); return len(got) == 1 })
	if got[0].Kind != "taken-out" || got[0].Commit != culprit || !strings.Contains(got[0].Why, "kept it there: broke good") || !strings.Contains(got[0].Output, "it is broken") {
		t.Errorf("explained %+v", got)
	}
	a.reproduces(got[0])
	a.git("rm", "-q", "broken")
	a.write("mended", "")
	a.git("commit", "-q", "-m", "mend it")
	if err := a.land(); err != nil {
		t.Fatal(err)
	}
	if got := a.explained(); len(got) != 0 {
		t.Errorf("still explains %+v", got)
	}
}

func TestExplainWorkThatWasHandedBack(t *testing.T) {
	a, b := healing(t, talks)
	a.work("it's;$(touch${IFS}oops)", "broken", "")
	a.handOver()
	a.work("clash", "x", "mine\n")
	a.handOver()
	a.git("switch", "-q", "main")
	a.pushAll("x")
	for range 3 {
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	got := a.explained()
	if len(got) != 2 {
		t.Fatalf("explained %+v", got)
	}
	for _, g := range got {
		if g.Kind != "handed-back" || g.Since == nil || time.Since(*g.Since) > time.Minute {
			t.Errorf("explained %+v", g)
		}
		a.reproduces(g)
		if g.Branch == "clash" {
			if len(g.Checks) != 0 || !strings.Contains(g.Why, "conflicts with main") {
				t.Errorf("clash: %+v", g)
			}
			a.git("merge", "--abort")
		} else if len(g.Checks) != 1 || !strings.Contains(g.Output, "it is broken") {
			t.Errorf("explained %+v", g)
		}
	}
	for only, want := range map[string]int{"clash": 1, got[0].Commit[:8]: 1, "main": 0} {
		a.out.Reset()
		if err := a.Explain(context.Background(), "main", only, false); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(a.out.String(), "HANDED BACK"); n != want {
			t.Errorf("explained %d breaks about %s, want %d", n, only, want)
		}
	}
	if bytes.Contains([]byte(a.git("status", "--porcelain")), []byte("oops")) {
		t.Error("a branch name ran as a command")
	}
}
