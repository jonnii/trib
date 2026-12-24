package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// risky makes main ask a hook about risk, and hands over a file on a branch each.
func risky(t *testing.T, hook string, files ...string) (a, b *fixture) {
	a, b = twoMachines(t)
	a.write("trib.yaml", strings.ReplaceAll(talks, "LOG", a.log)+"hooks:\n  risk: "+hook+"\n")
	a.git("commit", "-q", "-am", "ask about risk")
	a.git("push", "-q", "origin", "main")
	for _, file := range files {
		a.work("add-"+file, file, "1\n")
		a.handOver()
	}
	return a, b
}

func TestRiskyWorkIsTestedByItself(t *testing.T) {
	a, b := risky(t, "risk", "one", "pay", "two", "three", "bad")
	stop := b.watch()
	defer stop()
	seen := false
	patiently(t, "all of it lands", func() bool {
		for _, q := range a.queued().Requests {
			if q.Branch == "add-pay" && q.Risk != nil {
				seen = seen || q.Risk.String() == "risk: high, it is about money (tested by itself)"
			}
		}
		a.git("fetch", "-q", "origin")
		return strings.Count(a.remote("ls-tree", "-r", "--name-only", "main"), "\n") >= 5
	})
	if !seen {
		t.Error("the queue doesn't say how risky it is")
	}
	for _, line := range strings.Split(b.said(), "\n") {
		if strings.Contains(line, " together (") && strings.Contains(line, "add-pay") {
			t.Error(line)
		}
	}
	// It hears of each commit once.
	data, _ := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asked"))
	if asked := strings.Fields(string(data)); len(asked) != 5 || len(slices.Compact(slices.Sorted(slices.Values(asked)))) != 5 {
		t.Errorf("asked about %v", asked)
	}
}

func TestWorkLandsWithoutAnAnswerAboutRisk(t *testing.T) {
	for hook, says := range map[string]string{
		"absent": "trib-hook-absent isn't installed",
		"wrong":  `it has no "work"`,
	} {
		t.Run(hook, func(t *testing.T) {
			a, b := risky(t, hook, "one", "two")
			stop := b.watch()
			defer stop()
			patiently(t, "it lands", func() bool {
				return strings.Count(a.remote("ls-tree", "-r", "--name-only", "main"), "\n") >= 2
			})
			if n := strings.Count(b.said(), says); n != 1 {
				t.Errorf("said %q %d times:\n%s", says, n, b.said())
			}
		})
	}
}

func TestSlowRiskHookHoldsWorkUpOnlyBriefly(t *testing.T) {
	r := risks{found: make(chan riskAnswer), began: time.Now(), about: []string{"a"}}
	if !r.pending(Request{SHA: "a"}) || r.pending(Request{SHA: "b"}) {
		t.Error("only what it is asked about waits")
	}
	if r.began = time.Now().Add(-riskGrace); r.pending(Request{SHA: "a"}) {
		t.Error("it waits too long")
	}
}

func TestRiskyWorkGetsAGroupOfItsOwn(t *testing.T) {
	_, b, g, waiting := grouping(t, plain, "a", "b", "c")
	g.report.Risks = map[string]Risk{waiting[1].SHA: {Level: "high", Alone: true}}
	head := b.git("rev-parse", "origin/main")
	related, err := g.related(head, waiting)
	var groups []string
	for len(related) > 0 && err == nil {
		var m merging
		if m, related, err = g.fill(merging{lander: g.lander, head: head}, related); err == nil {
			var names []string
			for _, q := range m.work {
				names = append(names, q.Branch)
			}
			groups = append(groups, strings.Join(names, " "))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(groups, ", "); got != "work-0 work-2, work-1" {
		t.Errorf("groups are %s", got)
	}
}
