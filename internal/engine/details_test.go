package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestStatusTracesHoldToUnsubmittedThenFailedParent(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("base", "origin/main", "broken")
	a.onTop("middle", "base", "one")
	a.onTop("top", "middle", "two")
	b.says(`{"branches":[{"name":"middle","on":"base"}]}`)
	a.handOver()
	a.handOverBranch("middle")
	b.mustTick()
	q := a.queued()
	if len(q.Requests) != 2 || q.Requests[0].OnSource != "test" || q.Requests[1].OnSource != "git" || q.Requests[1].BlockedBy != "middle" || q.Requests[1].Next != "Run trib land on base first." {
		t.Fatalf("pending = %+v", q.Requests)
	}
	a.handOverBranch("base")
	b.mustTick()
	a.out.Reset()
	if err := a.writeStatus(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var s Snapshot
	if err := json.Unmarshal(a.out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Queue.Requests {
		if !strings.Contains(r.Next, "trib explain -only base") {
			t.Errorf("next for %s = %q", r.Branch, r.Next)
		}
	}
	a.out.Reset()
	if err := a.writeStatus(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"built on base (test)", "built on middle (git)", "trib explain -only base"} {
		if !strings.Contains(a.out.String(), want) {
			t.Errorf("missing %q in %s", want, a.out)
		}
	}
}

func TestNextStepFollowsCurrentHold(t *testing.T) {
	for _, tc := range []struct {
		parent Request
		want   string
	}{
		{Request{State: "held", Pull: &Pull{State: "review", Number: 8}}, "Get approval for pull request #8 on base."},
		{Request{State: "checking"}, "Wait for base"},
		{Request{State: "held", Restack: true, BlockedBy: "old"}, "Restack base"},
		{Request{State: "held", BlockedBy: "child"}, ""},
	} {
		tc.parent.Branch = "base"
		q := Queue{Requests: []Request{{Branch: "child", State: "held", On: "other", BlockedBy: "base"}, tc.parent}}
		q.nextSteps("main")
		if got := q.Requests[0].Next; !strings.HasPrefix(got, tc.want) || tc.want == "" && got != "" {
			t.Errorf("parent %+v: next = %q", tc.parent, got)
		}
	}
}

func TestStatusEvidenceFollowsInputs(t *testing.T) {
	a, _ := twoMachines(t)
	a.git("switch", "-qc", "work")
	a.write("one", "first")
	if err := a.Commit(t.Context(), CommitOptions{}, []string{"-m", "prove one"}); err != nil {
		t.Fatal(err)
	}
	proof := a.git("rev-parse", "HEAD")
	a.git("push", "-q", "origin", "work")
	b := a.queued().Branches[0]
	if b.Evidence["good"] != proof || len(b.Unproven) > 0 {
		t.Fatalf("before = %+v", b)
	}
	a.out.Reset()
	if err := a.writeStatus(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.out.String(), "good @ "+short(proof)) {
		t.Fatal(a.out)
	}
	a.write("one", "changed")
	a.git("commit", "-qm", "change input")
	a.handOver()
	r := a.queued().Requests[0]
	if len(r.Evidence) > 0 || !slices.Equal(r.Unproven, []string{"good"}) {
		t.Fatalf("after = %+v", r)
	}
}
