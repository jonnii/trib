package engine

import (
	"fmt"
	"slices"
	"testing"
)

func TestBatchPolicy(t *testing.T) {
	var b batchPolicy
	waiting := []Request{{SHA: "a"}, {SHA: "b"}, {SHA: "c"}, {SHA: "d"}}
	a := &attempt{head: "base", tree: "merged", work: waiting, failed: make([]plannedCheck, 1)}
	b, action := b.afterFailedLanding(a)
	if action != splitBatch {
		t.Fatal("expected bisection")
	}
	first := b.choose("base", waiting, nil)
	if len(first) != 2 || first[0].SHA != "a" || first[1].SHA != "b" || waiting[2].SHA != "c" {
		t.Fatal("wrong half or mutated queue")
	}
	b.accept(first)
	b.retain(waiting[3:])
	if next := b.choose("base", waiting[3:], nil); len(next) != 1 || next[0].SHA != "d" {
		t.Fatal("withdrawn request blocked remaining work")
	}
	b, action = b.afterFailedLanding(&attempt{work: waiting[3:]})
	if action != rejectSingle || b.limit != 2 {
		t.Fatalf("after rejection: %+v", b)
	}
	b.accept(first)
	if b.limit != 4 {
		t.Fatalf("limit = %d", b.limit)
	}
	a.before = []string{"test"}
	b, action = b.afterFailedLanding(a)
	if action != isolateFixes || len(b.choose("base", waiting, nil)) != 1 || len(b.choose("fixed", waiting, nil)) != 4 {
		t.Fatal("isolation should end when the target moves")
	}
}

func TestBatchFailureDecision(t *testing.T) {
	b := batchPolicy{failed: []EvidenceKey{"previous", "other"}}
	for _, test := range []struct {
		name   string
		size   int
		key    EvidenceKey // of what failed
		twice  bool
		before []string
		want   failureDecision
	}{
		{"possible fluke", 1, "new", false, nil, failureDecision{confirm: true, checkEnvironment: true}},
		{"already confirmed", 1, "new", true, nil, failureDecision{checkEnvironment: true}},
		{"failed in earlier batch", 1, "previous", false, nil, failureDecision{checkEnvironment: true}},
		{"broken branch", 1, "new", false, []string{"build"}, failureDecision{checkEnvironment: true}},
		{"split batch first", 2, "new", false, nil, failureDecision{}},
		{"batch on broken branch", 2, "new", false, []string{"build"}, failureDecision{checkEnvironment: true}},
	} {
		a := &attempt{work: make([]Request, test.size), failed: []plannedCheck{{key: test.key}}, before: test.before}
		if got := b.afterFailure(a, test.twice); got != test.want {
			t.Errorf("%s: got %+v, want %+v", test.name, got, test.want)
		}
	}
}

func TestBatchLandsWhatIsClearedFirst(t *testing.T) {
	var b batchPolicy
	waiting := []Request{{SHA: "a"}, {SHA: "b"}, {SHA: "c"}, {SHA: "d"}, {SHA: "new"}}
	b, _ = b.afterFailedLanding(&attempt{work: waiting[:4], suspects: waiting[1:3], failed: make([]plannedCheck, 1)})
	first := b.choose("base", waiting, nil)
	if len(first) != 2 || first[0].SHA != "a" || first[1].SHA != "d" {
		t.Fatalf("first %+v", first)
	}
	b.accept(first)
	if next := b.choose("base", waiting[1:], nil); len(next) != 1 || next[0].SHA != "b" {
		t.Fatalf("then %+v", next)
	}
}

func TestFailedLandingPolicy(t *testing.T) {
	for _, tc := range []struct {
		name           string
		size, previous int
		action         landingAction
		limit          int
	}{
		{"single on healthy target", 1, 0, rejectSingle, 4},
		{"single on broken target", 1, 1, rejectSingle, 8},
		{"only inherited failures", 2, 2, isolateFixes, 8},
		{"some new failures", 2, 1, splitBatch, 8},
		{"all new failures", 2, 0, splitBatch, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := batchPolicy{limit: 8, suspects: []string{"old"}, cleared: []string{"prior"}, failed: []EvidenceKey{"prior-key"}}
			a := &attempt{head: "target", work: []Request{{SHA: "a"}, {SHA: "b"}}[:tc.size], before: []string{"test", "lint"}[:tc.previous], failed: []plannedCheck{{key: "test"}, {key: "lint"}}}
			next, action := b.afterFailedLanding(a)
			if action != tc.action || next.limit != tc.limit {
				t.Fatalf("action %d, next %+v", action, next)
			}
			if b.limit != 8 || b.suspects[0] != "old" || b.cleared[0] != "prior" || b.failed[0] != "prior-key" {
				t.Fatalf("changed live policy: %+v", b)
			}
		})
	}
}

func TestOneBadPieceOnlyHalvesTheBatch(t *testing.T) {
	line := make([]Request, 40)
	for i := range line {
		line[i].SHA = fmt.Sprint(i)
	}
	// land tries what comes next, and takes it out of line if it lands or is the one to blame.
	land := func(b *batchPolicy, waiting []Request, bad string) (tried int, left []Request) {
		work := b.choose("base", waiting, nil)
		if contains(work, bad) {
			*b, _ = b.afterFailedLanding(&attempt{work: work, failed: make([]plannedCheck, 1)})
			if len(work) > 1 {
				return len(work), waiting
			}
		} else {
			b.accept(work)
		}
		return len(work), slices.DeleteFunc(slices.Clone(waiting), func(q Request) bool { return contains(work, q.SHA) })
	}
	try := func(b *batchPolicy, waiting []Request, bad string, want ...int) []Request {
		t.Helper()
		var tried []int
		for range want {
			var n int
			n, waiting = land(b, waiting, bad)
			tried = append(tried, n)
		}
		if !slices.Equal(tried, want) {
			t.Fatalf("tried %v, want %v", tried, want)
		}
		return waiting
	}
	// The second of 18 is bad, as on 2026-12-25, when 2 came next.
	var b batchPolicy
	try(&b, line[:18], "1", 18, 9, 4, 2, 1, 1, 9, 7)

	// Each batch has a bad one, so they get smaller.
	b = batchPolicy{ceiling: 32}
	left := try(&b, line, "0", 32, 16, 8, 4, 2, 1)
	left = try(&b, left, "1", 16, 8, 4, 2, 1)
	left = try(&b, left, "2", 8, 4, 2, 1)
	left = try(&b, left, "3", 4, 2, 1)
	left = try(&b, left, "4", 2, 1)
	// And bigger again once they pass.
	try(&b, left, "", 2, 4, 8, 16, 5)

	// Whatever fails outside of a search says nothing about the size of that.
	b = batchPolicy{limit: 8, size: 30, suspects: []string{"x", "y"}}
	if b, _ = b.afterFailedLanding(&attempt{work: line[:1], failed: make([]plannedCheck, 1)}); b.limit != 4 {
		t.Fatalf("limit = %d", b.limit)
	}
}

func TestBatchesDoNotCutAStack(t *testing.T) {
	var line []Request
	below := map[string][]Request{}
	for _, sha := range []string{"a", "s1", "s2", "s3", "b", "s4"} {
		if sha[0] == 's' {
			for _, q := range line {
				if q.SHA[0] == 's' {
					below[sha] = append(below[sha], q)
				}
			}
		}
		line = append(line, Request{SHA: sha})
	}
	for limit, want := range map[int]int{1: 1, 2: 4, 3: 4, 4: 4, 5: 6} {
		b := batchPolicy{limit: limit}
		if got := len(b.choose("base", line, below)); got != want {
			t.Errorf("with a limit of %d, took %d, want %d", limit, got, want)
		}
	}
	// On a broken branch, what mends it has to be told apart.
	if got := (batchPolicy{limit: 2, brokenHead: "base"}).choose("base", line[1:], below); len(got) != 1 {
		t.Errorf("took %d on a broken branch", len(got))
	}
	// A long stack doesn't go beyond what may ever land together, and its failure doesn't
	// raise the limit.
	var long []Request
	for i := range DefaultBatch + 8 {
		sha := fmt.Sprint(i)
		below[sha] = slices.Clone(long)
		long = append(long, Request{SHA: sha})
	}
	b := batchPolicy{limit: 2}
	work := b.choose("base", long, below)
	if len(work) != DefaultBatch {
		t.Errorf("took %d of a long stack", len(work))
	}
	b, _ = b.afterFailedLanding(&attempt{work: work, failed: make([]plannedCheck, 1)})
	if b, _ = b.afterFailedLanding(&attempt{work: work[:1], failed: make([]plannedCheck, 1)}); b.limit != 2 {
		t.Errorf("limit = %d after a stack failed", b.limit)
	}
}

func TestBatchCeilingAndRecovery(t *testing.T) {
	line := make([]Request, 130)
	for i := range line {
		line[i].SHA = fmt.Sprint(i)
	}
	for ceiling, want := range map[int]int{0: 64, 1: 1, 7: 7, -1: 130} {
		b := batchPolicy{ceiling: ceiling}
		take := func(n int) {
			t.Helper()
			if got := len(b.choose("base", line, nil)); got != n {
				t.Fatalf("ceiling %d took %d, want %d", ceiling, got, n)
			}
		}
		take(want)
		b, _ = b.afterFailedLanding(&attempt{work: line[:want]})
		b, _ = b.afterFailedLanding(&attempt{work: line[:1]})
		take(max(1, want/2))
		for range 2 {
			b.accept(line[:1])
		}
		take(want)
	}
}
