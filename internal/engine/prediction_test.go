package engine

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestShadowPredictsQueueWithoutProvidingEvidence(t *testing.T) {
	a, b := timedMachines(t)
	a.git("switch", "-qc", "mine")
	b.onTop("landed", "origin/main", "one")
	b.handOver()
	b.mustTick()
	b.onTop("waiting", "origin/main", "two")
	b.handOver()

	a.write("three", "")
	before := a.runs()
	err := a.CommitInSteps(t.Context(), CommitOptions{Target: "main", Shadow: true}, []string{"-m", "work"}, 0, func() *exec.Cmd {
		return exec.Command(os.Args[0], "commit", "-worker")
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := a.git("log", "-1", "--format=%B")
	p := readPredictions(msg)["good"]
	proofs := parseTrailers(msg)
	if a.runs() != before+1 || len(proofs) != 1 || proofs[0].key != p.Tip || p.Latest == p.Tip || p.Latest == p.Queue || p.Ahead != 1 {
		t.Fatalf("ran %d times, committed\n%s", a.runs()-before, msg)
	}
	b.mustTick()
	a.handOver()
	b.mustTick()
	a.wantLanded("landed waiting mine")
	stats, err := a.EvidenceStats(t.Context(), "main", EvidenceOptions{Runs: 1})
	if err != nil {
		t.Fatal(err)
	}
	c := stats.Checks["good"]
	if c.Main != 1 || stats.Unchecked != 0 || c.Seconds <= 0 {
		t.Fatalf("the landing should still run the check: %+v", c)
	}
	seconds := proofs[0].run.Seconds()
	want := PredictionCounts{Samples: 1, Changed: 1, AgentSeconds: seconds, MissedSeconds: seconds}
	if got := c.Shadow["latest"]; got == nil || *got != want {
		t.Fatalf("latest %+v, want %+v", got, want)
	}
	want.Matches, want.Covered, want.MissedSeconds, want.WorkerSeconds = 1, 1, 0, c.Seconds
	for _, policy := range []string{"queue", "queue<4"} {
		if got := c.Shadow[policy]; got == nil || *got != want {
			t.Fatalf("%s %+v, want %+v", policy, got, want)
		}
	}
}

func TestShadowCountsChangedInputsAndCreditsBatchOnce(t *testing.T) {
	var c EvidenceCounts
	c.score([]predictionSample{
		{prediction{"a", "a", "hit", 4}, 5, false},
		{prediction{"b", "b", "hit", 3}, 2, false},
		{prediction{"c", "c", "c", 0}, 9, false},
	}, "hit", true, 10)
	// A match when landing reused evidence can't save any more worker time.
	c.score([]predictionSample{{prediction{"d", "d", "hit", 1}, 3, false}}, "hit", false, 0)
	if got := *c.Shadow["queue"]; got != (PredictionCounts{Samples: 4, Changed: 3, Matches: 3, Covered: 1, AgentSeconds: 10, WorkerSeconds: 10}) {
		t.Fatal(got)
	}
	if got := *c.Shadow["queue<4"]; got != (PredictionCounts{Samples: 4, Changed: 2, Matches: 2, Covered: 1, AgentSeconds: 5, WorkerSeconds: 10}) {
		t.Fatal(got)
	}
	if got := *c.Shadow["latest"]; got != (PredictionCounts{Samples: 4}) {
		t.Fatal(got)
	}
}

func TestShadowResumeAndInvalidPredictions(t *testing.T) {
	at := steps{log: t.TempDir() + "/commit.log"}
	a, b := evidenceKey("a", "cmd"), evidenceKey("b", "cmd")
	p := prediction{a, a, b, 1}
	at.savePredictions("id", "main", map[string]prediction{"test": p})
	if at.loadPredictions("other", "main") != nil || at.loadPredictions("id", "else") != nil {
		t.Fatal("resumed a different attempt")
	}
	checks := at.loadPredictions("id", "main")
	trailers := appendPredictions([]string{trailer("test", a, time.Second, thisPlatform)}, checks)
	if len(trailers) != 2 || readPredictions(trailers[1])["test"] != p || len(parseTrailers(trailers[1])) != 0 {
		t.Fatal(trailers)
	}
	if len(appendPredictions([]string{trailer("test", b, time.Second, thisPlatform)}, checks)) != 1 {
		t.Fatal("wrong tip")
	}
	if len(readPredictions(strings.TrimSuffix(trailers[1], "1")+"-1\nTrib-Shadow: broken")) != 0 {
		t.Fatal("malformed predictions")
	}
	p.Queue = EvidenceKey("\n" + trailer("other", a, time.Second, thisPlatform))
	checks["test"] = p
	if len(appendPredictions(trailers[:1], checks)) != 1 {
		t.Fatal("invalid key")
	}
}

func TestShadowDepthUsesEachChecksFiles(t *testing.T) {
	f := newFixture(t)
	f.write("trib.yaml", "checks:\n  some:\n    run: echo selected\n    files: [src]\n  all: echo all\nstages:\n  - name: fast\n    checks: [some, all]\n")
	f.write("src/code", "base")
	f.commit("configure")
	base := f.git("rev-parse", "HEAD")
	f.write("other", "queued")
	f.commit("unrelated")
	other := f.git("rev-parse", "HEAD")
	f.write("src/new", "queued")
	f.commit("related")
	related := f.git("rev-parse", "HEAD")
	f.git("switch", "-qc", "mine", base)
	f.write("src/code", "mine")
	s, err := f.staging(CommitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	head, err := f.repo.commitTree(t.Context(), "staged\n", s.tree, base)
	if err != nil {
		t.Fatal(err)
	}
	q := &Queue{Requests: []Request{
		{Branch: "held", State: QueueStateHeld},
		{Branch: "returned", State: QueueStateReturned},
		{Branch: "mine", State: QueueStateWaiting},
		{Branch: "other", State: QueueStateChecking, SHA: other},
		{Branch: "related", State: QueueStateWaiting, SHA: related},
	}}
	got := f.predict(t.Context(), s, base, q, head, "mine")
	if got["some"].Ahead != 1 || got["all"].Ahead != 2 {
		t.Fatalf("predictions %+v", got)
	}
	f.git("switch", "-qc", "conflict", base)
	f.write("src/code", "theirs")
	f.commit("conflict")
	q.Requests = append(q.Requests, Request{Branch: "conflict", State: QueueStateWaiting, SHA: f.git("rev-parse", "HEAD")})
	if got := f.predict(t.Context(), s, base, q, head, "mine"); len(got) != 0 {
		t.Fatalf("partial prediction on conflict: %+v", got)
	}
}

func TestShadowRequiresCompatiblePlatformToSaveWork(t *testing.T) {
	f := newFixture(t)
	c := plannedCheck{name: "unit", Run: "echo test"}
	head := f.git("rev-parse", "HEAD")
	key := evidenceKey(f.git("rev-parse", "HEAD^{tree}"), c.Command())
	f.write("new", "changed")
	tree := f.git("write-tree")
	actual := evidenceKey(tree, c.Command())
	tip := tipEvidence{
		sha: head, coverage: &TipCoverage{},
		predictions: map[string]prediction{"unit": {key, actual, actual, 0}},
		tipPasses:   []evidence{{check: "unit", key: key, on: elsewhere}},
	}
	proof := evidence{check: "unit", key: actual, run: time.Second, on: thisPlatform}
	for _, anywhere := range []bool{false, true} {
		c.Anywhere = anywhere
		var counts EvidenceCounts
		if err := f.measureCheck(t.Context(), &EvidenceStats{}, &counts, c, tree, []tipEvidence{tip}, proof, nil); err != nil {
			t.Fatal(err)
		}
		if got := counts.Shadow["queue"]; got == nil || got.Matches != 1 || (got.WorkerSeconds == 1) != anywhere {
			t.Fatalf("anywhere=%v: %+v", anywhere, got)
		}
	}
}
