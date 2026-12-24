package server

import (
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/jonnii/trib/internal/engine"
)

var bounds = [...]int{5, 15, 30, 60, 90, 120, 180, 240, 300, 450, 600, 900, 1800, 3600, 7200, 21600, 86400}

// Only retain totals and the head they cover. The event log and the page's
// recent landings both age out, so neither can back a cumulative histogram.
type landingHistogram struct {
	mu      sync.Mutex
	head    string
	buckets [len(bounds)]int64
	count   int64
	sum     float64
}

func (h *landingHistogram) update(t *engine.Trib, commits []engine.Commit) error {
	seconds, rebuild, err := t.LandingTimes(commits, h.head)
	if err != nil {
		return err
	}
	if rebuild {
		h.head, h.buckets, h.count, h.sum = "", [len(bounds)]int64{}, 0, 0
	}
	for _, s := range seconds {
		for i, b := range bounds {
			if s <= float64(b) {
				h.buckets[i]++
			}
		}
		h.count++
		h.sum += s
	}
	if len(commits) > 0 {
		h.head = commits[0].SHA
	}
	return nil
}

var escapeLabel = strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\"", "\\\"")

func writeMetrics(w io.Writer, s *engine.Snapshot, h *landingHistogram) {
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
	for i, b := range bounds {
		fmt.Fprintf(w, "trib_time_to_land_seconds_bucket{le=\"%d\"} %d\n", b, h.buckets[i])
	}
	fmt.Fprintf(w, "trib_time_to_land_seconds_bucket{le=\"+Inf\"} %d\ntrib_time_to_land_seconds_sum %g\ntrib_time_to_land_seconds_count %d\n", h.count, h.sum, h.count)
	family("stage_commits_behind", "Commits past the verified tag.", "gauge")
	for _, stage := range s.Stages {
		fmt.Fprintf(w, "trib_stage_commits_behind{stage=\"%s\"} %d\n", escapeLabel.Replace(stage.Name), stage.Behind)
	}
	family("stage_state", "One for the current state of the stage, zero otherwise.", "gauge")
	for _, stage := range s.Stages {
		for _, state := range []string{"passed", "waiting", "checking", "failed", "stuck", "quiet"} {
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
	states := []string{"waiting", "held", "checking", "returned"}
	counts := map[string]int{}
	oldest := map[string]float64{}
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
