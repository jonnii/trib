package engine

import (
	"slices"

	"time"
)

// keepTimings is how many timings a report carries and a snapshot shows.
const keepTimings = 20

// Timing is how long checks took on one commit. Only checks that ran are in it.
type Timing struct {
	Commit string      `json:"commit"`
	By     string      `json:"by"`   // commit, land, clean, or run for trib run and trib watch
	Time   time.Time   `json:"time"` // when they finished
	Checks []CheckTime `json:"checks"`
}

type CheckTime struct {
	Name    string     `json:"name"`
	State   CheckState `json:"state"` // passed or failed
	Seconds float64    `json:"seconds"`
}

// newest drops all but the first few timings.
func newest(timings []Timing) []Timing {
	return timings[:min(len(timings), keepTimings)]
}

// stageTimings merges timings from several places, newest first, keeping only the
// checks that the stage has now.
func stageTimings(stage Stage, sources ...[]Timing) []Timing {
	var all []Timing
	for _, t := range slices.Concat(sources...) {
		var checks []CheckTime
		for _, c := range t.Checks {
			if slices.Contains(stage.Checks, c.Name) {
				checks = append(checks, c)
			}
		}
		if len(checks) > 0 {
			t.Checks = checks
			all = append(all, t)
		}
	}
	slices.SortStableFunc(all, func(a, b Timing) int { return b.Time.Compare(a.Time) })
	return newest(all)
}

// runDuration fills gaps in commit timings from the report already loaded
// when the watcher opened this stage. Clean audits run under different
// conditions. These estimates never supply evidence that a check passed.
func (r *reporter) runDuration(stage, name string) float64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stage != stage {
		return 0
	}
	var runs []Timing
	for _, timing := range r.report.Timings {
		if timing.By == "run" {
			runs = append(runs, timing)
		}
	}
	return typicalDuration(name, runs)
}
