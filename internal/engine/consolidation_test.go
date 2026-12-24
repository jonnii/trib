package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jonnii/trib/adapter"
)

// A real two-parent candidate with the same record Stackit stores. Neither
// member changes its base or gets a request of its own.
func preparedStack(t *testing.T) (a, b *fixture, p preparation, pulls []adapter.Pull) {
	a, b = withForge(t, "")
	a.onTop("bottom", "main", "one")
	a.onTop("top", "bottom", "two")
	p = preparation{1, "github.com/o/r", stackRevision{"main", a.git("rev-parse", "main")}, []stackMember{
		{stackRevision{"bottom", a.git("rev-parse", "bottom")}, 1, "main"},
		{stackRevision{"top", a.git("rev-parse", "top")}, 2, "bottom"},
	}}
	data, _ := json.Marshal(p)
	sha := a.git("commit-tree", "top^{tree}", "-p", "main", "-p", "top", "-m", "stack\n\n"+stackTrailer+string(data))
	a.git("push", "-q", "origin", sha+":refs/heads/"+p.branch())
	for _, m := range append(p.Members, stackMember{stackRevision{p.branch(), sha}, 3, "main"}) {
		pulls = append(pulls, adapter.Pull{Branch: m.Branch, Number: m.PR, Into: m.Base, Head: m.SHA, URL: fmt.Sprintf("https://%s/pull/%d", p.Repository, m.PR)})
	}
	return
}

func (f *fixture) stackReviews(pulls []adapter.Pull) {
	f.t.Helper()
	data, _ := json.Marshal(adapter.PullsAnswer{Pulls: pulls})
	f.answers("pulls", string(data))
}

func TestStackitApproval(t *testing.T) {
	for _, mode := range []string{"individual", "combined", "revoked", "moved"} {
		t.Run(mode, func(t *testing.T) {
			a, b, p, pulls := preparedStack(t)
			sha := pulls[2].Head
			id, err := a.repo.emptyCommit(context.Background(), sha, "stack\n\nTrib-Stackit-PR: 3\n")
			if err != nil {
				t.Fatal(err)
			}
			a.git("push", "-q", "origin", id+":"+requestPrefix("main")+p.branch())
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
				if a.remoteMain() != p.Base.SHA {
					t.Fatal("landed a stale stack")
				}
				return
			}
			b.mustTick()
			a.wantLanded(p.branch())
			a.git("merge-base", "--is-ancestor", sha, a.remoteMain())
		})
	}
}

func TestStackitRejectsDifferentTree(t *testing.T) {
	a, _, p, _ := preparedStack(t)
	data, _ := json.Marshal(p)
	bad := a.git("commit-tree", "bottom^{tree}", "-p", "main", "-p", "top", "-m", "stack\n\n"+stackTrailer+string(data))
	if _, err := a.repo.preparation(p.branch(), bad, "main", p.Base.SHA); err == nil {
		t.Error("accepted different tree")
	}
}
