package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMetricsOfAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAnswerTimes()
		h := a.measure(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(300 * time.Millisecond) }))
		for _, asked := range []string{"GET /", "GET /promote/production/74d9", "GET /status.json", "GET /live", "GET /made-up.json", "GET /page.json", "GET /v/12/page.js", "POST /status.json"} {
			method, path, _ := strings.Cut(asked, " ")
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
		}
		var b strings.Builder
		a.write(&b)
		for _, line := range []string{
			`trib_answer_seconds_count{answer="page"} 2`, `trib_answer_seconds_sum{answer="page"} 0.6`,
			`trib_answer_seconds_bucket{answer="status",le="0.25"} 0`, `trib_answer_seconds_bucket{answer="status",le="0.5"} 1`, `trib_answer_seconds_bucket{answer="status",le="+Inf"} 1`,
			`trib_answer_seconds_bucket{answer="manifest",le="30"} 0`, `trib_answer_seconds_count{answer="manifest"} 0`,
		} {
			if !strings.Contains(b.String(), line+"\n") {
				t.Errorf("no %s in\n%s", line, b.String())
			}
		}
		if strings.Contains(b.String(), "made-up") {
			t.Error("somebody can add to the metrics")
		}
	})
}

func TestMetricsHaveThePagesAnswers(t *testing.T) {
	tr, git := pageRepo(t)
	git("commit", "-m", "initial")
	h := Handler(t.Context(), tr, "main", "")
	body := ""
	for _, path := range []string{"/status.json", "/metrics"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		body = w.Body.String()
	}
	if !strings.Contains(body, "trib_answer_seconds_count{answer=\"status\"} 1\n") {
		t.Error(body)
	}
}
