package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func pageRepo(t *testing.T) (*engine.Trib, func(...string) string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.org")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "trib.yaml"), []byte("checks:\n  good: echo ok\nstages:\n  - name: fast\n    checks: [good]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "trib.yaml")
	tr, err := engine.Open(dir, io.Discard, engine.Options{Local: true, Jobs: 1})
	if err != nil {
		t.Fatal(err)
	}
	return tr, git
}

func TestMetrics(t *testing.T) {
	tr, git := pageRepo(t)
	land := func(wait string) engine.Commit {
		git("commit", "--allow-empty", "-m", "test", "-m", "Trib-Landed: secret-branch request=abc waited="+wait)
		return engine.Commit{SHA: git("rev-parse", "HEAD")}
	}
	land("invalid")
	first := land("15s")
	const token = "test-only-metrics-secret"
	page := handler(t.Context(), tr, "main", "password", map[string]string{"/metrics": token}, false, nil)
	get := func(h http.Handler, path, auth string, status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		if auth == "basic" {
			r.SetBasicAuth("trib", "password")
		} else if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || status == 200 && !strings.Contains(w.Header().Get("Content-Type"), "version=0.0.4") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	get(page, "/metrics", "", 401)
	get(page, "/metrics", "bad", 401)
	get(page, "/status.json", token, 401)
	const news = "test-only-news-secret"
	agents := handler(t.Context(), tr, "main", "password", map[string]string{engine.ChangesPath: news}, false, nil)
	get(agents, engine.ChangesPath+"?on=other", news, 404)
	get(agents, engine.ChangesPath+"?on=main", "bad", 401)
	for _, path := range []string{"/metrics", "/status.json", "/live", engine.OutputPath + "?tape=x"} {
		get(agents, path, news, 401)
	}
	// trib profile has these at a socket, for the one who runs trib. The package that
	// answers there adds them to Go's default server too, which the page isn't.
	get(page, "/debug/pprof/heap", "", 401)
	get(page, "/debug/pprof/heap", "basic", 404)
	get(Handler(t.Context(), tr, "missing", "password"), "/metrics", "basic", 503)
	for _, auth := range []string{"basic", token} {
		body := get(page, "/metrics", auth, 200)
		for _, line := range []string{"# TYPE trib_time_to_land_seconds histogram", "trib_time_to_land_seconds_bucket{le=\"5\"} 0", "trib_time_to_land_seconds_bucket{le=\"15\"} 1", "trib_time_to_land_seconds_bucket{le=\"+Inf\"} 1", "trib_time_to_land_seconds_count 1", "trib_time_to_land_seconds_sum 15"} {
			if !strings.Contains(body, line+"\n") {
				t.Fatalf("missing %s in %s", line, body)
			}
		}
		if strings.Contains(body, "secret-branch") || strings.Contains(body, "trib_queue_requests") {
			t.Fatal(body)
		}
	}
	var h landingHistogram
	check := func(commits []engine.Commit, n int64, sum float64) {
		t.Helper()
		if err := h.update(tr, commits); err != nil || h.count != n || h.sum != sum {
			t.Fatalf("count %d sum %g err %v", h.count, h.sum, err)
		}
	}
	check([]engine.Commit{first}, 1, 15)
	second := land("10s approval=3s queue=2s verification=4s merge=1s")
	check([]engine.Commit{second, first}, 2, 25)
	check([]engine.Commit{second, first}, 2, 25)
	if h.approval.count != 1 || h.approval.sum != 3 || h.queue.sum != 2 || h.verification.sum != 4 || h.merge.sum != 1 {
		t.Fatal("incorrect phase totals")
	}
	check([]engine.Commit{first}, 1, 15)
	if h.merge.count != 0 {
		t.Fatal("retained phases after history rewrite")
	}
	if body := get(Handler(t.Context(), tr, "main", "password"), "/metrics", "basic", 200); !strings.Contains(body, "trib_time_to_land_seconds_count 2\n") || !strings.Contains(body, `trib_landing_phase_seconds_bucket{phase="verification",le="5"} 1`) {
		t.Fatal(body)
	}
}

func TestMetricsGauges(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &engine.Snapshot{Taken: now, Queue: &engine.Queue{
		Requests: []engine.Request{{State: "waiting", Time: now.Add(-20 * time.Second)}, {State: "waiting", Time: now.Add(-10 * time.Second)}, {State: "held", Time: now.Add(time.Second)}},
		Worker:   &engine.Worker{Updated: now, Pool: &engine.PoolStatus{Workers: []engine.WorkerStatus{{Most: 4, Running: map[string]int{"kind": 2}}}, Waiting: map[string]int{"kind": 3}}},
	}, Stages: []engine.StageSnapshot{{Name: "fast", State: "passed", Timings: []engine.Timing{
		{Checks: []engine.CheckTime{{Name: "a\"\\\nb", Seconds: 2.5}}},
		{Checks: []engine.CheckTime{{Name: "a\"\\\nb", Seconds: 4}}},
	}}}}
	var b strings.Builder
	writeMetrics(&b, s, &landingHistogram{}, engine.TestSummary{})
	for _, line := range []string{"trib_queue_requests{state=\"waiting\"} 2", "trib_queue_requests{state=\"returned\"} 0", "trib_queue_oldest_request_age_seconds{state=\"waiting\"} 20", "trib_queue_oldest_request_age_seconds{state=\"held\"} 0", "trib_stage_state{stage=\"fast\",state=\"passed\"} 1", "trib_check_last_duration_seconds{stage=\"fast\",check=\"a\\\"\\\\\\nb\"} 2.5", "trib_pool_slots 4", "trib_pool_running_jobs 2", "trib_pool_waiting_jobs 3"} {
		if !strings.Contains(b.String(), line+"\n") {
			t.Errorf("missing %q in %s", line, b.String())
		}
	}
	if strings.Count(b.String(), "trib_check_last_duration_seconds{") != 1 {
		t.Error("duplicate check")
	}
}

func TestMetricsOfTests(t *testing.T) {
	var b strings.Builder
	writeMetrics(&b, &engine.Snapshot{Queue: &engine.Queue{}}, &landingHistogram{}, engine.TestSummary{Checks: []engine.CheckTotals{{Name: "test", Known: 9, Runs: 40, Flaky: 2, Wasted: 61.5}}})
	for _, line := range []string{`trib_tests{check="test"} 9`, `trib_test_runs_14d{check="test"} 40`, `trib_test_flaky_runs_14d{check="test"} 2`, `trib_test_flaky_seconds_14d{check="test"} 61.5`, `trib_tests_muted{check="test"} 0`} {
		if !strings.Contains(b.String(), line+"\n") {
			t.Errorf("no %s in\n%s", line, b.String())
		}
	}
}
