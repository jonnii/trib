package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// Version identifies the binary, never the repository it is watching.
func Version() string {
	if v := os.Getenv("TRIB_VERSION"); v != "" {
		return v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return ""
}

// Heartbeats are disposable. Keeping them separate from the event log keeps
// an idle queue from accumulating a permanent event every minute.

type Worker struct {
	Version      string      `json:"version,omitempty"`
	Updated      time.Time   `json:"updated"`
	Capabilities []string    `json:"capabilities"`
	State        WorkerState `json:"state"`
	// OnlyChecks means that it doesn't land work, so what is in line stays there.
	OnlyChecks bool          `json:"only_checks,omitempty"`
	Request    RequestID     `json:"request,omitempty"`
	Checks     []CheckStatus `json:"checks,omitempty"`
	// Pool has the machines that run the checks, if this one doesn't.
	Pool *PoolStatus `json:"pool,omitempty"`
}

func (r Repo) readWorker(branch string) (Worker, error) {
	var w Worker
	err := r.readReport(protocol.Workers+branch, &w)
	return w, err
}

type workerReporter struct {
	mu      sync.Mutex
	request RequestID
	checks  []CheckStatus
	wake    chan struct{}
}

func (w *workerReporter) progress(request RequestID, checks []CheckStatus) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if request == "" && w.request == "" {
		return
	}
	w.request, w.checks = request, slices.Clone(checks)
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

type poolReporter interface {
	changes() <-chan struct{}
	status() *PoolStatus
}

func (l *lander) reportWorker(ctx context.Context, lands bool) func() {
	ctx, cancel := context.WithCancel(ctx)
	w := &workerReporter{wake: make(chan struct{}, 1)}
	l.worker = w
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(0)
		defer timer.Stop()
		var sent time.Time
		var jobs <-chan struct{}
		pool, _ := l.backend.(poolReporter)
		if pool != nil {
			jobs = pool.changes()
		}
		claimed := !lands
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.wake:
				timer.Reset(max(settle, between-time.Since(sent)))
				continue
			case <-jobs:
				timer.Reset(max(settle, between-time.Since(sent)))
				continue
			case <-timer.C:
			}
			name := strings.TrimPrefix(protocol.Workers, protocol.Root) + l.branch
			if !claimed {
				claimed = l.events.claim(ctx, name) == nil
			}
			if l.events.takenOver(name) {
				timer.Reset(beat)
				continue
			}
			w.mu.Lock()
			report := Worker{Version: Version(), Updated: time.Now(), Capabilities: []string{"progressive-stacks", goesOn, "hotfixes", "combined-stacks", "priorities"}, Request: w.request, Checks: w.checks}
			w.mu.Unlock()
			if !lands {
				// Requests wait until somebody turns landing on, but nobody does the rest.
				report.Capabilities, report.OnlyChecks = report.Capabilities[:2], true
			}
			if pool != nil {
				report.Pool = pool.status()
			}
			data, err := json.Marshal(report)
			if err == nil {
				err = l.repo.publish(ctx, protocol.Workers+l.branch, string(data), true)
			}
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(l.out, "couldn't report worker status: %v\n", err)
			}
			sent = time.Now()
			timer.Reset(beat)
		}
	}()
	return func() { cancel(); <-done }
}

func (r Repo) workerStatus(branch string, checking *Verdict, requests ...Request) *Worker {
	var w Worker
	if err := r.readReport(protocol.Workers+branch, &w); err != nil || w.Updated.IsZero() {
		return nil
	}
	return w.status(time.Now(), checking, requests)
}

// status reconciles a heartbeat with the reported batch. It may mark a
// waiting request as checking when an older watcher omitted the batch.
func (w Worker) status(now time.Time, checking *Verdict, requests []Request) *Worker {
	quiet := now.Sub(w.Updated) > quietAfter
	w.State = WorkerStateOnline
	// Older watchers cleared Checking when unrelated work overtook a batch.
	// Only recover a live check for this exact attempt. Holds and returns win.
	if checking == nil && w.Request != "" && !quiet {
		for i := range requests {
			q := &requests[i]
			if q.id() != w.Request || q.State != QueueStateWaiting {
				continue
			}
			for _, c := range w.Checks {
				if c.State == CheckStateRunning && c.Started != nil && !c.Started.After(w.Updated) {
					if checking == nil || c.Started.Before(checking.Time) {
						checking = &Verdict{Request: w.Request, Time: *c.Started}
						q.State, q.Since = QueueStateChecking, checking.Time
					}
				}
			}
		}
	}
	if checking == nil || checking.Request != w.Request {
		w.Checks = nil
		w.Request = ""
	}
	if checking != nil {
		w.State = WorkerStateChecking
	}
	if quiet {
		w.State = WorkerStateQuiet
		w.Checks, w.Pool = nil, nil
	}
	return &w
}

// Summary describes the worker and its last heartbeat.
func (w *Worker) Summary() string {
	version := short(w.Version)
	if version == "" {
		version = "unknown version"
	}
	return fmt.Sprintf("worker %s, %s, last report %s ago, capabilities %s", version, w.State, max(0, time.Since(w.Updated)).Round(time.Second), strings.Join(w.Capabilities, ", "))
}

// ProgressText describes the checks currently reported by the worker.
func (w *Worker) ProgressText() string {
	return w.progressAt(time.Now())
}

// A zero time leaves out changing clocks for the landing progress display.
func (w *Worker) progressAt(now time.Time) string {
	if w == nil {
		return ""
	}
	if w.State == WorkerStateQuiet {
		return "worker reports stopped"
	}
	var parts []string
	for _, c := range w.Checks {
		state := string(c.State)
		if c.Evidence != "" {
			state = "proven"
		}
		if !now.IsZero() && c.State == "running" && c.Started != nil {
			state += " " + max(0, now.Sub(*c.Started)).Round(time.Second).String()
			if c.TypicalSeconds > 0 {
				state += " (typically " + seconds(c.TypicalSeconds) + ")"
			}
		}
		parts = append(parts, c.Name+" "+state)
	}
	if remaining := w.remaining(now); !now.IsZero() && remaining > 0 {
		parts = append(parts, "about "+remaining.String()+" left on running checks")
	}
	return strings.Join(parts, ", ")
}

// Use the median of recent successful runs. A single slow run can skew a mean.
func typicalDuration(name string, timings []Timing) float64 {
	var runs []float64
	for _, t := range timings {
		for _, c := range t.Checks {
			if c.Name == name && c.Seconds > 0 && c.State == CheckStatePassed {
				runs = append(runs, c.Seconds)
			}
		}
	}
	if len(runs) < 3 {
		return 0
	}
	slices.Sort(runs)
	return (runs[(len(runs)-1)/2] + runs[len(runs)/2]) / 2
}

// Parallel checks finish with the slowest one. Don't forecast time for
// unscheduled work, missing history, or a run already beyond its median.
func (w *Worker) remaining(now time.Time) time.Duration {
	var longest time.Duration
	for _, c := range w.Checks {
		switch c.State {
		case CheckStatePassed:
			continue
		case CheckStateWaiting, CheckStateFailed:
			return 0
		case CheckStateRunning:
			if c.Started == nil || c.TypicalSeconds <= 0 || c.Started.After(now) {
				return 0
			}
			left := time.Duration(c.TypicalSeconds*float64(time.Second)) - now.Sub(*c.Started)
			if left <= 0 {
				return 0
			}
			longest = max(longest, left)
		default:
			return 0
		}
	}
	return longest.Round(time.Second)
}
