package server

import (
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/jonnii/trib/internal/engine"
)

var bounds = [...]float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 15, 30, 60, 90, 120, 180, 240, 300, 450, 600, 900, 1800, 3600, 7200, 21600, 86400}

// Only retain totals and the head they cover. The event log and the page's
// recent landings both age out, so neither can back a cumulative histogram.
type landingHistogram struct {
	mu sync.Mutex
	landingTotals
}

type landingTotals struct {
	head string
	histogram
	approval, queue, verification, merge histogram
}

type histogram struct {
	bounds  []float64 // those of landings if there are none
	buckets []int64
	count   int64
	sum     float64
}

func (h *histogram) limits() []float64 {
	if h.bounds == nil {
		return bounds[:]
	}
	return h.bounds
}

func (h *histogram) observe(seconds float64) {
	limits := h.limits()
	if h.buckets == nil {
		h.buckets = make([]int64, len(limits))
	}
	for i, b := range limits {
		if seconds <= b {
			h.buckets[i]++
		}
	}
	h.count++
	h.sum += seconds
}

// write takes the name and value of a label, or neither.
func (h *histogram) write(w io.Writer, name, key, value string) {
	label, prefix := "", ""
	if key != "" {
		label = "{" + key + "=\"" + value + "\"}"
		prefix = key + "=\"" + value + "\","
	}
	for i, b := range h.limits() {
		n := int64(0)
		if h.buckets != nil {
			n = h.buckets[i]
		}
		fmt.Fprintf(w, "trib_%s_bucket{%sle=\"%g\"} %d\n", name, prefix, b, n)
	}
	fmt.Fprintf(w, "trib_%s_bucket{%sle=\"+Inf\"} %d\n", name, prefix, h.count)
	fmt.Fprintf(w, "trib_%s_sum%s %g\ntrib_%s_count%s %d\n", name, label, h.sum, name, label, h.count)
}

func (h *landingHistogram) update(t *engine.Trib, commits []engine.Commit) error {
	times, rebuild, err := t.LandingTimes(commits, h.head)
	if err != nil {
		return err
	}
	if rebuild {
		h.landingTotals = landingTotals{}
	}
	for _, timing := range times {
		h.observe(timing.Seconds)
		if p := timing.Phases; p != nil {
			h.approval.observe(p.Approval.Seconds())
			h.queue.observe(p.Queue.Seconds())
			h.verification.observe(p.Verification.Seconds())
			h.merge.observe(p.Merge.Seconds())
		}
	}
	if len(commits) > 0 {
		h.head = commits[0].SHA
	}
	return nil
}

var escapeLabel = strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\"", "\\\"")

func writeMetrics(w io.Writer, s *engine.Snapshot, h *landingHistogram, tests engine.TestSummary) {
	family := func(name, help, kind string) {
		fmt.Fprintf(w, "# HELP trib_%s %s\n# TYPE trib_%s %s\n", name, help, name, kind)
	}
	gauge := func(name, help string, value any) {
		family(name, help, "gauge")
		fmt.Fprintf(w, "trib_%s %v\n", name, value)
	}
	flag := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	gauge("snapshot_timestamp_seconds", "Unix time of the latest successful snapshot.", s.Taken.Unix())
	family("time_to_land_seconds", "Seconds from handover to landing for each timed request on the first-parent history.", "histogram")
	h.write(w, "time_to_land_seconds", "", "")
	const phase = "landing_phase_seconds"
	family(phase, "Wall time by phase of a landing with complete phase data.", "histogram")
	h.approval.write(w, phase, "phase", "approval")
	h.queue.write(w, phase, "phase", "queue")
	h.verification.write(w, phase, "phase", "verification")
	h.merge.write(w, phase, "phase", "merge")
	family("stage_commits_behind", "Commits past the verified tag.", "gauge")
	for _, stage := range s.Stages {
		fmt.Fprintf(w, "trib_stage_commits_behind{stage=\"%s\"} %d\n", escapeLabel.Replace(stage.Name), stage.Behind)
	}
	family("stage_state", "One for the current state of the stage, zero otherwise.", "gauge")
	for _, stage := range s.Stages {
		for _, state := range engine.StageStates() {
			fmt.Fprintf(w, "trib_stage_state{stage=\"%s\",state=\"%s\"} %d\n", escapeLabel.Replace(stage.Name), state, flag(stage.State == state))
		}
	}
	family("check_last_duration_seconds", "Duration of the latest recorded run of each check in recent stage timings.", "gauge")
	for _, stage := range s.Stages {
		seen := map[string]bool{}
		for _, run := range stage.Timings {
			for _, check := range run.Checks {
				if !seen[check.Name] {
					fmt.Fprintf(w, "trib_check_last_duration_seconds{stage=\"%s\",check=\"%s\"} %g\n", escapeLabel.Replace(stage.Name), escapeLabel.Replace(check.Name), check.Seconds)
					seen[check.Name] = true
				}
			}
		}
	}
	q := s.Queue
	if q == nil {
		return
	}
	gauge("queue_stopped", "One if a stop or queue error prevents landing.", flag(q.Stopped != nil || q.Error != ""))
	gauge("queue_paused", "One while a person has paused landing.", flag(q.Pause.LandingText() != ""))
	states := engine.QueueStates()
	counts := map[engine.QueueState]int{}
	oldest := map[engine.QueueState]float64{}
	for _, r := range q.Requests {
		counts[r.State]++
		if !r.Time.IsZero() {
			oldest[r.State] = max(oldest[r.State], s.Taken.Sub(r.Time).Seconds())
		}
	}
	family("queue_requests", "Requests by current state, including work returned to its author.", "gauge")
	for _, state := range states {
		fmt.Fprintf(w, "trib_queue_requests{state=\"%s\"} %d\n", state, counts[state])
	}
	family("queue_oldest_request_age_seconds", "Longest time since handover by current state, zero if empty.", "gauge")
	for _, state := range states {
		fmt.Fprintf(w, "trib_queue_oldest_request_age_seconds{state=\"%s\"} %g\n", state, oldest[state])
	}
	if len(tests.Checks) > 0 {
		for _, m := range []struct {
			name, help string
			of         func(engine.CheckTotals) any
		}{
			{"tests", "Tests in the reports of a check.", func(c engine.CheckTotals) any { return c.Known }},
			{"test_runs_14d", "Runs of a check that reported its tests, in the last 14 days.", func(c engine.CheckTotals) any { return c.Runs }},
			{"test_flaky_runs_14d", "How many of these failed on files that also passed.", func(c engine.CheckTotals) any { return c.Flaky }},
			{"tests_muted", "Tests whose failures don't count now.", func(c engine.CheckTotals) any { return c.Muted }},
			{"test_flaky_seconds_14d", "How long those took.", func(c engine.CheckTotals) any { return c.Wasted }},
		} {
			family(m.name, m.help, "gauge")
			for _, c := range tests.Checks {
				fmt.Fprintf(w, "trib_%s{check=\"%s\"} %v\n", m.name, escapeLabel.Replace(c.Name), m.of(c))
			}
		}
	}
	if q.Worker == nil {
		return
	}
	gauge("worker_last_report_timestamp_seconds", "Unix time of the last worker report.", q.Worker.Updated.Unix())
	if p := q.Worker.Pool; p != nil {
		var running, waiting, slots int
		for _, worker := range p.Workers {
			slots += worker.Most
			for _, n := range worker.Running {
				running += n
			}
		}
		for _, n := range p.Waiting {
			waiting += n
		}
		gauge("pool_workers", "Connected pool workers.", len(p.Workers))
		gauge("pool_slots", "Total job concurrency offered by pool workers.", slots)
		gauge("pool_running_jobs", "Jobs running in the pool.", running)
		gauge("pool_waiting_jobs", "Jobs waiting in the pool.", waiting)
		gauge("pool_unserved_kinds", "Waiting job kinds no worker accepts.", len(p.NoTaker))
	}
}
