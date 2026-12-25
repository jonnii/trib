package engine

import "testing"

func TestBatchPolicy(t *testing.T) {
	var b batchPolicy
	waiting := []Request{{SHA: "a"}, {SHA: "b"}, {SHA: "c"}, {SHA: "d"}}
	a := &attempt{head: "base", tree: "merged", work: waiting, failed: make([]plannedCheck, 1)}
	b, action := b.afterFailedLanding(a)
	if action != splitBatch {
		t.Fatal("expected bisection")
	}
	first := b.choose("base", waiting)
	if len(first) != 2 || first[0].SHA != "a" || first[1].SHA != "b" || waiting[2].SHA != "c" {
		t.Fatal("wrong half or mutated queue")
	}
	b.accept(first)
	b.retain(waiting[3:])
	if next := b.choose("base", waiting[3:]); len(next) != 1 || next[0].SHA != "d" {
		t.Fatal("withdrawn request blocked remaining work")
	}
	b, action = b.afterFailedLanding(&attempt{work: waiting[3:]})
	if action != rejectSingle || b.limit != 4 || b.landed != 0 {
		t.Fatalf("after rejection: %+v", b)
	}
	b.accept(first)
	if b.limit != 8 {
		t.Fatalf("limit = %d", b.limit)
	}
	a.before = []string{"test"}
	b, action = b.afterFailedLanding(a)
	if action != isolateFixes || len(b.choose("base", waiting)) != 1 || len(b.choose("fixed", waiting)) != 4 {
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
	first := b.choose("base", waiting)
	if len(first) != 2 || first[0].SHA != "a" || first[1].SHA != "d" {
		t.Fatalf("first %+v", first)
	}
	b.accept(first)
	if next := b.choose("base", waiting[1:]); len(next) != 1 || next[0].SHA != "b" {
		t.Fatalf("then %+v", next)
	}
}

func TestFailedLandingPolicy(t *testing.T) {
	for _, tc := range []struct {
		name           string
		size, previous int
		action         landingAction
		limit, landed  int
	}{
		{"single on healthy target", 1, 0, rejectSingle, 6, 0},
		{"single on broken target", 1, 1, rejectSingle, 8, 3},
		{"only inherited failures", 2, 2, isolateFixes, 8, 3},
		{"some new failures", 2, 1, splitBatch, 8, 3},
		{"all new failures", 2, 0, splitBatch, 8, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := batchPolicy{limit: 8, landed: 3, suspects: []string{"old"}, cleared: []string{"prior"}, failed: []EvidenceKey{"prior-key"}}
			a := &attempt{head: "target", work: []Request{{SHA: "a"}, {SHA: "b"}}[:tc.size], before: []string{"test", "lint"}[:tc.previous], failed: []plannedCheck{{key: "test"}, {key: "lint"}}}
			next, action := b.afterFailedLanding(a)
			if action != tc.action || next.limit != tc.limit || next.landed != tc.landed {
				t.Fatalf("action %d, next %+v", action, next)
			}
			if b.limit != 8 || b.landed != 3 || b.suspects[0] != "old" || b.cleared[0] != "prior" || b.failed[0] != "prior-key" {
				t.Fatalf("changed live policy: %+v", b)
			}
		})
	}
}
