package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestBranchActivity(t *testing.T) {
	recent := time.Now().Add(-90 * time.Second)
	quiet := recent.Add(-3 * time.Hour)
	var out strings.Builder
	writeBranches(&out, []engine.Branch{
		{Name: "now", Title: "Work on now", Hotfix: "production", Started: &recent},
		{Name: "quiet", Title: "Work on quiet", Started: &quiet, Time: quiet, State: "quiet"},
		{Name: "asleep", State: "dormant"},
	}, nil)
	const want = `
being worked on:
  Work on now (now)
           hotfix for production, started 1m ago, no commits yet
  Work on quiet (quiet)
           started 3h ago, no commits yet, no activity for 3h
  nothing for over a day on asleep
`
	if out.String() != want {
		t.Fatal(out.String())
	}
}

func TestQueueStackMembers(t *testing.T) {
	ended := time.Now()
	q := &engine.Queue{
		Branches: []engine.Branch{
			{Name: "base", SHA: "abc", Title: "submitted", Pull: &engine.Pull{Number: 1}},
			{Name: "asks", SHA: "new", Title: "more work", Pull: &engine.Pull{Number: 2, URL: "https://forge.example/asks"}},
			{Name: "old", Pull: &engine.Pull{Number: 3, Ended: &ended, State: "closed"}},
		},
		Requests: []engine.Request{
			{State: engine.QueueStateReturned, Branch: "base", Next: "trib explain -only base"},
			{State: engine.QueueStateWaiting, Branch: "top", On: "middle", OnSource: "git", Time: ended,
				Passed: []string{"good"}, Evidence: map[string]string{"good": "123456789"},
				Stack: &engine.StackSummary{Members: []engine.StackPull{{Branch: "base", SHA: "abc", PR: 1}, {Branch: "asks", SHA: "old", PR: 2}}}},
		},
	}
	var out strings.Builder
	writeQueue(&out, q)
	got := out.String()
	for _, want := range []string{"more work (asks)", "https://forge.example/asks", "pull request #3 was closed", "1 waiting to land", "1 of 1, submitted", "built on middle (git)", "trib explain -only base", "good @ 12345678"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "submitted (base)") || strings.Count(got, "(asks)") != 1 || q.Branches[0].Name != "base" {
		t.Fatal(got)
	}
	out.Reset()
	writeBranches(&out, q.Branches[2:], nil)
	if strings.Contains(out.String(), "being worked on") {
		t.Fatal(out.String())
	}
}
