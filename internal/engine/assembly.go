package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// Assembly counts landings and the checks charged to completed runs in
// the same window. Waits are for individual changes, including queue time.
type Assembly struct {
	Batches          int     `json:"batches"`
	Changes          int     `json:"changes"`
	MeanSize         float64 `json:"meanSize"`
	MedianSize       float64 `json:"medianSize"`
	Largest          int     `json:"largest"`
	P50              float64 `json:"p50"`
	P95              float64 `json:"p95"`
	Max              float64 `json:"max"`
	WorkerPerChange  float64 `json:"workerSecondsPerChange"`
	Ahead            int     `json:"ahead"`
	Hits             int     `json:"hits"`
	Discarded        int     `json:"discarded"`
	DiscardedSeconds float64 `json:"discardedWorkerSeconds"`
	Overlap          float64 `json:"overlapSeconds"`
}

// The ordinary event reader strips report edits. Keep queue transitions
// here so that even older watchers can be measured without new events.
func (r Repo) assemblyEvents(branch string) ([]Event, error) {
	tip, err := r.ref(protocol.Events + branch)
	if err != nil || tip == "" {
		return nil, err
	}
	return r.eventsSince("", tip)
}

// aheadWindows tracks when each predicted run stopped being speculative.
// Older, compacted events may have no queue edits. Don't guess for them.
func aheadWindows(events []Event) (map[string]time.Time, error) {
	var queue any
	end := map[string]time.Time{}
	active := map[string]bool{}
	for _, e := range events {
		for key, changes := range e.Changes {
			if !strings.HasPrefix(key, "queue/") {
				continue
			}
			for _, change := range changes {
				next, err := change.make(queue)
				if err != nil {
					return nil, err
				}
				queue = next
			}
			report, _ := queue.(map[string]any)
			data, err := json.Marshal(report["groups"])
			if err != nil {
				return nil, err
			}
			var groups []Trial
			if err := json.Unmarshal(data, &groups); err != nil {
				return nil, err
			}
			now := map[string]bool{}
			for _, g := range groups {
				if g.Ahead > 0 && g.Run.ID != "" {
					now[g.Run.ID] = true
				}
			}
			for id := range active {
				if !now[id] {
					end[id] = e.Time
				}
			}
			active = now
		}
	}
	return end, nil
}

// A hit means the predicted base came true and the answer counted,
// including a failure that led to a split. The overlap is an upper bound
// on wall time saved, not a claim about when work would otherwise land.
func measureAssembly(events []Event, runs []*landingRun) (*Assembly, error) {
	end, err := aheadWindows(events)
	if err != nil {
		return nil, err
	}
	a := &Assembly{}
	var sizes, waits []float64
	var total float64
	for _, r := range runs {
		if n := len(r.waits); n > 0 {
			sizes = append(sizes, float64(n))
			waits = append(waits, r.waits...)
			a.Largest = max(a.Largest, n)
		}
		var worker float64
		for _, job := range r.jobs {
			worker += job.take.Seconds()
		}
		total += worker
		until, ok := end[r.id]
		if !ok {
			continue
		}
		a.Ahead++
		switch r.state {
		case RunPassed, RunFailed, RunSplit:
			a.Hits++
			if len(r.jobs) > 0 {
				last := r.checked
				if last.After(until) {
					last = until
				}
				first := r.jobs[0].begin
				for _, job := range r.jobs[1:] {
					first = min(first, job.begin)
				}
				a.Overlap += max(0, (last.Sub(r.from) - first).Seconds())
			}
		default:
			a.Discarded++
			a.DiscardedSeconds += worker
		}
	}
	a.Batches, a.Changes = len(sizes), len(waits)
	if a.Changes > 0 {
		slices.Sort(waits)
		a.MeanSize = float64(a.Changes) / float64(a.Batches)
		a.MedianSize = middle(sizes)
		a.P50 = middle(waits)
		a.P95 = waits[(95*a.Changes-1)/100]
		a.Max = waits[a.Changes-1]
		a.WorkerPerChange = total / float64(a.Changes)
	}
	return a, nil
}
