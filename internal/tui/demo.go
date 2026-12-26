package tui

import (
	"fmt"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

var scenes = []string{"busy", "broken", "paused", "silent", "healthy", "many branches", "many workers"}

// The shop from the web dashboard, with a small set of reports for trying the
// keyboard, different terminal sizes and failure states without a server.
func sample(scene string, now time.Time) *engine.Snapshot {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	const head = "7c09ed15"
	start := ago(74 * time.Second)
	w := &engine.Worker{State: engine.WorkerStateOnline, Updated: now}
	q := &engine.Queue{Worker: w}
	s := &engine.Snapshot{Repo: "shop", Branch: "origin/main", Taken: now, Queue: q,
		Commits: []engine.Commit{
			{SHA: head, Title: "Show delivery dates in the basket", Author: "ann", Time: ago(9 * time.Minute)},
			{SHA: "3ad72448", Title: "Cache the price list", Author: "sam", Time: ago(35 * time.Minute)},
			{SHA: "cc12afb0", Title: "Sort search results by price", Author: "lee", Time: ago(time.Hour)},
		},
		Stages: []engine.StageSnapshot{
			{Name: "fast", State: "passed", Tagged: head, Target: head, Checks: []engine.CheckStatus{{Name: "test", State: "passed"}}},
			{Name: "soak", State: "passed", Tagged: head, Target: head},
			{Name: "staging", State: "passed", Tagged: head, Environment: &engine.EnvironmentSnapshot{Running: head}},
			{Name: "production", State: "passed", Tagged: "cc12afb0", Environment: &engine.EnvironmentSnapshot{Running: "cc12afb0", Behind: 2, Ready: head}},
		},
	}
	switch scene {
	case "healthy":
		return s
	case "broken":
		s.Stages[0] = engine.StageSnapshot{Name: "fast", State: "failed", Target: head, Tagged: "3ad72448", Behind: 1,
			Checks:   []engine.CheckStatus{{Name: "format", State: "passed"}, {Name: "test", State: "failed"}},
			Searches: []engine.SearchStatus{{Check: "test", Among: 1, Answer: "TestStock failed on " + head}}}
		s.Stages[1].Tagged = "3ad72448"
		s.Stages[1].Target = "3ad72448"
		s.Stages[1].Behind = 1
		s.Stages[2].Environment = &engine.EnvironmentSnapshot{Running: "3ad72448", Behind: 1}
		s.Stages[2].Tagged = "3ad72448"
		s.Stages[3].Environment.Ready = ""
		return s
	case "paused":
		q.Pause = &engine.QueuePause{Landing: &engine.Paused{By: "Ann", Why: "moving the database"}}
	case "silent":
		w.State = engine.WorkerStateQuiet
		w.Updated = ago(7 * time.Minute)
	}
	s.Stages[1] = engine.StageSnapshot{Name: "soak", State: "checking", Tagged: "3ad72448", Behind: 1, Target: head,
		Checks: []engine.CheckStatus{{Name: "soak", State: "running", Started: &start}}}
	s.Stages[2].Environment = &engine.EnvironmentSnapshot{Running: "3ad72448", Behind: 1}
	s.Stages[2].Tagged = "3ad72448"
	s.Stages[3].Environment.Ready = "3ad72448"
	q.Requests = []engine.Request{
		{Branch: "cart/total", Title: "Round totals in the cart", Author: "sam", State: "checking"},
		{Branch: "fix/double", Title: "Don’t charge twice", Author: "kim", State: "waiting", First: &engine.First{By: "Kim", Why: "duplicate payments"}},
		{Branch: "search/index", Title: "Index products by name", Author: "ann", State: "waiting"},
		{Branch: "search/box", Title: "Add a search box to the header", Author: "ann", State: "held", On: "search/index", Pull: &engine.Pull{Number: 32, State: "review"}, Why: "Pull request #32 needs approval", Since: ago(40 * time.Minute)},
		{Branch: "search/filters", Title: "Filter results by size and color", Author: "ann", State: "held", On: "search/box", Pull: &engine.Pull{Number: 33, State: "review"}, Why: "Pull request #33 needs approval", Since: ago(38 * time.Minute)},
		{Branch: "mail/queue", Title: "Send mail from a queue", Author: "kim", State: "waiting"},
		{Branch: "stock/api", Title: "Read stock from the new API", Author: "lee", State: "returned", Why: "test failed", Log: "--- FAIL: TestStock (0.31s)\n    stock_test.go:42: got 3, want 4", Since: ago(12 * time.Minute)},
		{Branch: "cart/rows", Title: "Draw the basket as a table", Author: "sam", State: "returned", Why: "conflicts with main in basket.go", Since: ago(4 * time.Hour)},
	}
	if scene == "many branches" {
		for i := range 56 {
			q.Requests = append(q.Requests, engine.Request{Branch: fmt.Sprintf("shop/%d", i), Title: fmt.Sprintf("Import catalog %d", i+1), Author: "jo", State: "waiting"})
		}
	}
	for i := range q.Requests {
		r := &q.Requests[i]
		r.SHA = fmt.Sprintf("%08x", 0x22cafe00+i)
		if r.Since.IsZero() {
			r.Since = ago(45 * time.Second)
		}
	}
	q.Branches = []engine.Branch{{Name: "search/typos", Title: "Find products despite typos", Author: "ann", SHA: "15feaf90", State: "active", Time: ago(6 * time.Minute)}}
	if scene != "silent" {
		w.Checks = []engine.CheckStatus{{Name: "format", State: "passed"}, {Name: "vet", State: "passed"}, {Name: "test", State: "running"}}
		w.Pool = &engine.PoolStatus{Waiting: map[string]int{"fast": 1}, Workers: []engine.WorkerStatus{
			{Name: "worker-7f9c", Most: 3, Jobs: []engine.PoolJob{{Kind: "fast", Check: "test", Since: ago(40 * time.Second), Commit: q.Requests[0].SHA}}},
			{Name: "worker-b21d", Most: 3, Jobs: []engine.PoolJob{{Kind: "soak", Check: "soak", Since: start, Commit: head}}},
		}}
		if scene == "many workers" {
			for i := range 32 {
				w.Pool.Workers = append(w.Pool.Workers, engine.WorkerStatus{Name: fmt.Sprintf("worker-%04d", i), Most: 4})
			}
		}
	}
	return s
}
