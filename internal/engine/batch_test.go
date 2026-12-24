package engine

import "testing"

func TestBatchPolicy(t *testing.T) {
	var b batchPolicy
	waiting := []Request{{SHA: "a"}, {SHA: "b"}, {SHA: "c"}, {SHA: "d"}}
	a := &attempt{head: "base", tree: "merged", work: waiting, failed: make([]plannedCheck, 1)}
	if b.retry(a) {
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
	b.reject(true)
	if b.limit != 4 || b.landed != 0 {
		t.Fatalf("after rejection: %+v", b)
	}
	b.accept(first)
	if b.limit != 8 {
		t.Fatalf("limit = %d", b.limit)
	}
	a.before = []string{"test"}
	if !b.retry(a) || len(b.choose("base", waiting)) != 1 || len(b.choose("fixed", waiting)) != 4 {
		t.Fatal("isolation should end when the target moves")
	}
}

func TestBatchFailureDecision(t *testing.T) {
	b := batchPolicy{failed: []string{"previous", "other"}}
	for _, test := range []struct {
		name   string
		size   int
		key    string // of what failed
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
	b.retry(&attempt{work: waiting[:4], suspects: waiting[1:3], failed: make([]plannedCheck, 1)})
	first := b.choose("base", waiting)
	if len(first) != 2 || first[0].SHA != "a" || first[1].SHA != "d" {
		t.Fatalf("first %+v", first)
	}
	b.accept(first)
	if next := b.choose("base", waiting[1:]); len(next) != 1 || next[0].SHA != "b" {
		t.Fatalf("then %+v", next)
	}
}
