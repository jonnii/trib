package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

// preparedStack makes a stack of two and a pull request that combines them. Neither member
// changes its base or gets a request of its own.
func preparedStack(t *testing.T) (a, b *fixture, plan adapter.StackPlan, pulls []adapter.Pull) {
	a, b = withForge(t, "")
	a.onTop("bottom", "main", "one")
	a.onTop("top", "bottom", "two")
	sha := a.git("commit-tree", "top^{tree}", "-p", "main", "-p", "top", "-m", "stack")
	a.git("push", "-q", "origin", sha+":refs/heads/combined")
	member := func(branch, commit, into string, number int) adapter.StackMember {
		return adapter.StackMember{Branch: branch, Commit: commit, Into: into, Number: number, URL: fmt.Sprintf("https://forge.example/%d", number)}
	}
	all := member("combined", sha, "main", 3)
	plan = adapter.StackPlan{Combines: true, Combined: &all, Members: []adapter.StackMember{
		member("bottom", a.git("rev-parse", "bottom"), "main", 1), member("top", a.git("rev-parse", "top"), "bottom", 2)}}
	for _, m := range append(slices.Clone(plan.Members), all) {
		pulls = append(pulls, adapter.Pull{Branch: m.Branch, Number: m.Number, Into: m.Into, Head: m.Commit, URL: m.URL})
	}
	return
}

func (f *fixture) stackReviews(pulls []adapter.Pull) {
	f.t.Helper()
	data, _ := json.Marshal(adapter.PullsAnswer{Pulls: pulls})
	f.answers("pulls", string(data))
}

func TestCombinedApproval(t *testing.T) {
	for _, mode := range []string{"individual", "combined", "revoked", "moved"} {
		t.Run(mode, func(t *testing.T) {
			a, b, p, pulls := preparedStack(t)
			sha, base := pulls[2].Head, a.remoteMain()
			trailer, err := stackOnRequest(p)
			if err != nil {
				t.Fatal(err)
			}
			id, err := a.repo.emptyCommit(context.Background(), sha, "stack\n\n"+trailer)
			if err != nil {
				t.Fatal(err)
			}
			a.git("push", "-q", "origin", id+":"+protocol.RequestPrefix("main")+p.Combined.Branch)
			pulls[0].Reviews = approved(pulls[0].Head)
			b.stackReviews(pulls)
			b.mustTick()
			a.wantState("held", "or approve #2 individually")
			summary := a.queued().Requests[0].Stack
			if summary == nil || summary.Approval != "pending" || len(summary.Members) != 2 || !summary.Members[0].Approved || summary.Members[1].Approved {
				t.Fatalf("review summary: %+v", summary)
			}
			if mode == "individual" {
				pulls[1].Reviews = approved(pulls[1].Head)
			} else {
				pulls[2].Reviews = approved(sha)
			}
			pulls[1].Draft = true
			b.stackReviews(pulls)
			b.mustTick()
			a.wantState("held", "still a draft")
			if a.queued().Requests[0].Stack != nil {
				t.Fatal("draft hidden by stack")
			}
			pulls[1].Draft = false
			pulls[1].Reviews = append(pulls[1].Reviews, adapter.Review{By: "bob", Says: adapter.Changes, Commit: pulls[1].Head})
			b.stackReviews(pulls)
			b.mustTick()
			a.wantState("returned", "asked for changes")
			pulls[1].Reviews = pulls[1].Reviews[:len(pulls[1].Reviews)-1]
			b.stackReviews(pulls)
			if mode == "revoked" || mode == "moved" {
				b.backend = raceBackend{b.backend, func() {
					if mode == "revoked" {
						pulls[2].Reviews = nil
						b.stackReviews(pulls)
					} else {
						a.git("commit", "--allow-empty", "-qm", "changed")
						a.git("push", "-q", "origin", "top")
					}
				}}
				b.mustTick()
				if a.remoteMain() != base {
					t.Fatal("landed a stale stack")
				}
				return
			}
			b.mustTick()
			a.wantLanded(p.Combined.Branch)
			a.git("merge-base", "--is-ancestor", sha, a.remoteMain())
		})
	}
}

func TestCombinedIsOnlyTheStack(t *testing.T) {
	a, _, good, _ := preparedStack(t)
	base := a.git("rev-parse", "main")
	if err := a.repo.checkCombined(&good, "main", base); err != nil {
		t.Fatal(err)
	}
	commit := func(tree string, parents ...string) func(p *adapter.StackPlan) {
		args := []string{"commit-tree", tree, "-m", "stack"}
		for _, parent := range parents {
			args = append(args, "-p", parent)
		}
		sha := a.git(args...)
		return func(p *adapter.StackPlan) { p.Combined.Commit = sha }
	}
	for name, change := range map[string]func(p *adapter.StackPlan){
		"other files":             commit("bottom^{tree}", "main", "top"),
		"another parent":          commit("top^{tree}", "main", "bottom"),
		"one parent":              commit("top^{tree}", "main"),
		"not based on the target": commit("top^{tree}", "bottom", "top"),
		"another target":          func(p *adapter.StackPlan) { p.Combined.Into = "release" },
		"no combined one":         func(p *adapter.StackPlan) { p.Combined = nil },
		"a number twice":          func(p *adapter.StackPlan) { p.Members[1].Number = 1 },
		"its own number":          func(p *adapter.StackPlan) { p.Members[1].Number = 3 },
		"an empty member":         func(p *adapter.StackPlan) { p.Members[0].Commit = p.Members[1].Commit },
		"in the wrong order": func(p *adapter.StackPlan) {
			p.Members[0].Commit, p.Members[1].Commit = p.Members[1].Commit, p.Members[0].Commit
		},
	} {
		all := *good.Combined
		bad := adapter.StackPlan{Combines: true, Combined: &all, Members: slices.Clone(good.Members)}
		change(&bad)
		if err := a.repo.checkCombined(&bad, "main", base); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
