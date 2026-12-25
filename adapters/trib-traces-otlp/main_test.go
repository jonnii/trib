package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Two pieces are tried together, one of them breaks a check, and each is tried again.
const story = `
{"time":"2026-12-25T10:00:00Z","kind":"work-started","branch":"a","commit":"a0"}
{"time":"2026-12-25T10:00:10Z","kind":"work-handed-over","branch":"a","commit":"a1","title":"Add a","by":"Ann","id":"req-a"}
{"time":"2026-12-25T10:00:20Z","kind":"work-handed-over","branch":"b","commit":"b1","title":"Add b","by":"Ben","id":"req-b"}
{"time":"2026-12-25T10:00:21Z","kind":"work-held","branch":"b","commit":"b1","why":"nobody approved it yet"}
{"time":"2026-12-25T10:00:25Z","kind":"work-released","branch":"b","commit":"b1"}
{"time":"2026-12-25T10:00:30Z","kind":"work-checking","branch":"a","commit":"a1","among":2,"run":"r1","base":"m0"}
{"time":"2026-12-25T10:00:30Z","kind":"work-checking","branch":"b","commit":"b1","among":2,"run":"r1","base":"m0"}
{"time":"2026-12-25T10:00:31Z","kind":"check-started","branch":"a","commit":"a1","stage":"fast","check":"test","run":"r1"}
{"time":"2026-12-25T10:00:31Z","kind":"check-started","branch":"a","commit":"a1","stage":"fast","check":"lint","run":"r1"}
{"time":"2026-12-25T10:00:40Z","kind":"check-failed","branch":"a","commit":"a1","stage":"fast","check":"test","seconds":9,"run":"r1"}
{"time":"2026-12-25T10:00:41Z","kind":"run-ended","branch":"a","commit":"a1","checks":["test"],"why":"test failed","state":"split","run":"r1"}
{"time":"2026-12-25T10:00:42Z","kind":"work-checking","branch":"a@a1a1a1a1","commit":"a1","among":1,"run":"r2","from":"r1","base":"m0"}
{"time":"2026-12-25T10:00:42Z","kind":"check-skipped","branch":"a","commit":"a1","stage":"fast","check":"lint","evidence":"a1","run":"r2"}
{"time":"2026-12-25T10:00:50Z","kind":"check-passed","branch":"a","commit":"a1","stage":"fast","check":"test","seconds":5,"run":"r2"}
{"time":"2026-12-25T10:00:51Z","kind":"work-landed","branch":"a","commit":"m1","seconds":41,"among":1,"run":"r2","base":"m0"}
{"time":"2026-12-25T10:01:00Z","kind":"work-returned","branch":"b","commit":"b1","why":"conflicts with main"}
{"time":"2026-12-25T10:01:01Z","kind":"work-gone","branch":"a","commit":"a1"}
{"time":"2026-12-25T10:02:00Z","kind":"work-landed","branch":"c","commit":"m2","seconds":30,"among":1}
`

func told(t *testing.T, story string) (all []trace) {
	t.Helper()
	seen := newTracer()
	for line := range strings.Lines(strings.TrimSpace(story)) {
		var e event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if it, ended := seen.take(e); ended {
			all = append(all, it)
		}
	}
	if len(seen.open) > 0 {
		t.Errorf("%d pieces are left", len(seen.open))
	}
	return all
}

// drawn has a line for each span, with its place in the trace in seconds.
func drawn(it trace) string {
	var out strings.Builder
	names := map[string]string{it.root.id: it.root.name}
	for _, s := range append([]span{it.root}, it.children...) {
		if s.parent != "" {
			names[s.id] = names[s.parent] + " > " + s.name
		}
		fmt.Fprintf(&out, "%s %g-%g %s", names[s.id], s.start.Sub(it.root.start).Seconds(), s.end.Sub(it.root.start).Seconds(), s.result)
		if s.why != "" {
			fmt.Fprintf(&out, " (%s)", s.why)
		}
		out.WriteString("\n")
	}
	return out.String()
}

func TestATraceHasAllThatHappenedToAPiece(t *testing.T) {
	all := told(t, story)
	want := []string{`RUN land 0-41 success
RUN land > try 20-31 failure (test failed)
RUN land > try > test 21-30 failure (test failed)
RUN land > try > lint 21-31 cancellation
RUN land > try 32-41 success
RUN land > try > lint 32-32 skip
RUN land > try > test 35-40 success
`, `RUN land 0-40 failure (conflicts with main)
RUN land > held 1-5 success
RUN land > try 10-21 failure (test failed)
RUN land > try > test 11-20 failure (test failed)
RUN land > try > lint 11-21 cancellation
`, `RUN land 0-30 success
`}
	if len(all) != len(want) {
		t.Fatalf("%d traces, want %d", len(all), len(want))
	}
	ids := map[string]bool{}
	for i, it := range all {
		if got := drawn(it); got != want[i] {
			t.Errorf("got\n%swant\n%s", got, want[i])
		}
		for _, s := range append([]span{it.root}, it.children...) {
			if len(it.id) != 32 || len(s.id) != 16 || ids[s.id] {
				t.Errorf("bad or repeated id %s in %s", s.id, it.id)
			}
			ids[s.id] = true
		}
	}
	if again := told(t, story); again[0].id != all[0].id || again[0].children[2].id != all[0].children[2].id {
		t.Error("the same events have other ids the second time")
	}
}

func TestATryThatTribNeverEndedWasInterrupted(t *testing.T) {
	all := told(t, `
{"time":"2026-12-25T10:00:00Z","kind":"work-handed-over","branch":"a","commit":"a1","id":"x"}
{"time":"2026-12-25T10:00:01Z","kind":"work-checking","branch":"a","commit":"a1","run":"r1"}
{"time":"2026-12-25T10:00:02Z","kind":"check-started","branch":"a","commit":"a1","check":"test","run":"r1"}
{"time":"2026-12-25T10:00:09Z","kind":"work-checking","branch":"a","commit":"a1","run":"r2"}
{"time":"2026-12-25T10:00:12Z","kind":"work-dropped","branch":"a","commit":"a1"}`)
	const want = "RUN land 0-12 cancellation\nRUN land > try 1-2 cancellation\nRUN land > try > test 2-2 cancellation\nRUN land > try 9-9 cancellation\n"
	if len(all) != 1 || drawn(all[0]) != want {
		t.Errorf("got %d\n%s", len(all), drawn(all[0]))
	}
}

func TestItForgetsWhatNobodyMentions(t *testing.T) {
	seen := newTracer()
	at := time.Now()
	seen.take(event{Kind: "work-checking", Branch: "a", Commit: "a1", Run: "r1", Time: at})
	seen.take(event{Kind: "work-started", Branch: "b", Time: at.Add(2 * memory)})
	if len(seen.open)+len(seen.runs) > 0 {
		t.Errorf("remembers %d pieces and %d runs", len(seen.open), len(seen.runs))
	}
}

// collector refuses the first few requests.
func collector(t *testing.T, refuse int, with int) (url string, got *[]*http.Request, bodies *[][]byte) {
	got, bodies = new([]*http.Request), new([][]byte)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*got, *bodies = append(*got, r), append(*bodies, body)
		if len(*got) <= refuse {
			w.WriteHeader(with)
			return
		}
		w.Write([]byte(`{"partialSuccess":{}}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, got, bodies
}

func TestItSendsWhatOpenTelemetryAsksFor(t *testing.T) {
	url, got, bodies := collector(t, 0, 0)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", url+"/")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=Basic%20abc=, x-scope=1")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=production")
	if err := run(context.Background(), []string{"-page", "https://trib.example/"}, strings.NewReader(story), io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 {
		t.Fatalf("%d requests, want all in one", len(*got))
	}
	r := (*got)[0]
	if r.URL.Path != "/v1/traces" || r.Header.Get("Authorization") != "Basic abc=" || r.Header.Get("X-Scope") != "1" || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("sent %s with %v", r.URL, r.Header)
	}
	var sent traces
	if err := json.Unmarshal((*bodies)[0], &sent); err != nil || len(sent.ResourceSpans) != 3 {
		t.Fatalf("%v, %d traces", err, len(sent.ResourceSpans))
	}
	first := sent.ResourceSpans[0]
	about, _ := json.Marshal(first.Resource)
	const resource = `{"attributes":[{"key":"deployment.environment.name","value":{"stringValue":"production"}},{"key":"service.name","value":{"stringValue":"trib"}},` +
		`{"key":"cicd.pipeline.name","value":{"stringValue":"land"}},{"key":"cicd.pipeline.run.id","value":{"stringValue":"req-a"}},` +
		`{"key":"cicd.pipeline.run.url.full","value":{"stringValue":"https://trib.example/?show=run+r2"}}]}`
	if string(about) != resource {
		t.Errorf("resource is %s", about)
	}
	root, _ := json.Marshal(first.ScopeSpans[0].Spans[0])
	for _, want := range []string{`"kind":2`, `"startTimeUnixNano":"1798192810000000000"`, `{"key":"cicd.pipeline.result","value":{"stringValue":"success"}}`, `{"key":"trib.landed.together","value":{"intValue":"1"}}`, `"status":{}`} {
		if !bytes.Contains(root, []byte(want)) {
			t.Errorf("no %s in %s", want, root)
		}
	}
	failed, _ := json.Marshal(first.ScopeSpans[0].Spans[2])
	for _, want := range []string{`"kind":1`, `"parentSpanId":"`, `"status":{"code":2,"message":"test failed"}`, `{"key":"cicd.pipeline.task.run.result","value":{"stringValue":"failure"}}`, `{"key":"error.type"`} {
		if !bytes.Contains(failed, []byte(want)) {
			t.Errorf("no %s in %s", want, failed)
		}
	}
}

func TestOnlyWhatEndsFromNowOn(t *testing.T) {
	url, got, _ := collector(t, 0, 0)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", url)
	if err := run(context.Background(), []string{"-new"}, strings.NewReader(story), io.Discard); err != nil || len(*got) != 0 {
		t.Errorf("%v, %d requests", err, len(*got))
	}
}

func TestItTriesAgainOnlyIfThatCanHelp(t *testing.T) {
	for _, tc := range []struct {
		refuse, with, requests int
		fails                  bool
	}{{2, 503, 3, false}, {9, 429, tries, true}, {1, 400, 1, true}} {
		url, got, bodies := collector(t, tc.refuse, tc.with)
		x, err := newExporter(func(name string) string { return map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": url}[name] }, "")
		if err != nil {
			t.Fatal(err)
		}
		x.pause = time.Millisecond
		if err := x.send(context.Background(), told(t, story)); (err != nil) != tc.fails || len(*got) != tc.requests {
			t.Errorf("%d: %v after %d requests, want %d", tc.with, err, len(*got), tc.requests)
		}
		if last := len(*bodies) - 1; !bytes.Equal((*bodies)[0], (*bodies)[last]) {
			t.Error("the retry sent something else")
		}
	}
}

func TestBadSettingsArentRepeated(t *testing.T) {
	for name, value := range map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "secret:4318", "OTEL_EXPORTER_OTLP_HEADERS": "secret"} {
		_, err := newExporter(func(n string) string { return map[string]string{name: value}[n] }, "")
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
