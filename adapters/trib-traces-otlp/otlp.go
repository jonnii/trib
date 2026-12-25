package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The protocol in JSON, see https://opentelemetry.io/docs/specs/otlp/. The names of the
// attributes come from https://opentelemetry.io/docs/specs/semconv/cicd/cicd-spans/.
type (
	traces struct {
		ResourceSpans []resourceSpans `json:"resourceSpans"`
	}
	resourceSpans struct {
		Resource   resource     `json:"resource"`
		ScopeSpans []scopeSpans `json:"scopeSpans"`
	}
	resource struct {
		Attributes []keyValue `json:"attributes"`
	}
	scopeSpans struct {
		Scope scope      `json:"scope"`
		Spans []spanJSON `json:"spans"`
	}
	scope struct {
		Name string `json:"name"`
	}
	spanJSON struct {
		TraceID      string     `json:"traceId"`
		SpanID       string     `json:"spanId"`
		ParentSpanID string     `json:"parentSpanId,omitempty"`
		Name         string     `json:"name"`
		Kind         int        `json:"kind"`
		Start        string     `json:"startTimeUnixNano"`
		End          string     `json:"endTimeUnixNano"`
		Attributes   []keyValue `json:"attributes"`
		Status       status     `json:"status"`
	}
	status struct {
		Code    int    `json:"code,omitempty"`
		Message string `json:"message,omitempty"`
	}
	keyValue struct {
		Key   string         `json:"key"`
		Value map[string]any `json:"value"`
	}
)

const (
	kindInternal = 1
	kindServer   = 2
	statusError  = 2
)

func values(attributes []attribute) []keyValue {
	all := []keyValue{}
	for _, a := range attributes {
		switch v := a.value.(type) {
		case string:
			if v != "" {
				all = append(all, keyValue{a.key, map[string]any{"stringValue": v}})
			}
		case int:
			// The protocol writes 64-bit numbers as strings.
			all = append(all, keyValue{a.key, map[string]any{"intValue": strconv.Itoa(v)}})
		}
	}
	return all
}

type exporter struct {
	url      string
	headers  http.Header
	resource []attribute
	page     string
	client   *http.Client
	pause    time.Duration // before the first retry; each one after it waits twice as long
}

// newExporter reads the variables that OpenTelemetry has for all exporters, as described at
// https://opentelemetry.io/docs/specs/otel/protocol/exporter/.
func newExporter(env func(string) string, page string) (*exporter, error) {
	x := &exporter{headers: http.Header{}, page: strings.TrimSuffix(page, "/"), client: &http.Client{Timeout: 10 * time.Second}, pause: time.Second}
	x.url = env("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	if x.url == "" {
		x.url = strings.TrimSuffix(cmp.Or(env("OTEL_EXPORTER_OTLP_ENDPOINT"), "http://localhost:4318"), "/") + "/v1/traces"
	}
	if to, err := url.Parse(x.url); err != nil || to.Host == "" || to.Scheme != "http" && to.Scheme != "https" {
		return nil, errors.New("OTEL_EXPORTER_OTLP_ENDPOINT has to be an http or https address, such as http://localhost:4318")
	}
	headers, err := pairs(cmp.Or(env("OTEL_EXPORTER_OTLP_TRACES_HEADERS"), env("OTEL_EXPORTER_OTLP_HEADERS")))
	if err != nil {
		return nil, fmt.Errorf("OTEL_EXPORTER_OTLP_HEADERS %w", err)
	}
	for _, h := range headers {
		x.headers.Set(h.key, h.value.(string))
	}
	if x.resource, err = pairs(env("OTEL_RESOURCE_ATTRIBUTES")); err != nil {
		return nil, fmt.Errorf("OTEL_RESOURCE_ATTRIBUTES %w", err)
	}
	named := func(a attribute) bool { return a.key == "service.name" }
	if name := env("OTEL_SERVICE_NAME"); name != "" || !slices.ContainsFunc(x.resource, named) {
		x.resource = append(slices.DeleteFunc(x.resource, named), attribute{"service.name", cmp.Or(name, "trib")})
	}
	return x, nil
}

// pairs reads name=value,name=value. It doesn't repeat them in errors, as they can be secret.
func pairs(list string) (all []attribute, err error) {
	for pair := range strings.SplitSeq(list, ",") {
		if pair = strings.TrimSpace(pair); pair == "" {
			continue
		}
		name, value, ok := strings.Cut(pair, "=")
		if value, err = url.PathUnescape(strings.TrimSpace(value)); !ok || err != nil {
			return nil, errors.New("has to look like name=value,name=value, with % signs only for encoded characters")
		}
		all = append(all, attribute{strings.TrimSpace(name), value})
	}
	return all, nil
}

func (x *exporter) encode(all []trace) traces {
	var out traces
	for _, t := range all {
		about := append(slices.Clone(x.resource), attribute{"cicd.pipeline.name", "land"},
			attribute{"cicd.pipeline.run.id", cmp.Or(t.request, t.id)}, attribute{"cicd.pipeline.run.url.full", x.link(t.root.run)})
		spans := []spanJSON{}
		for _, s := range append([]span{t.root}, t.children...) {
			spans = append(spans, x.span(t.id, s))
		}
		out.ResourceSpans = append(out.ResourceSpans, resourceSpans{resource{values(about)}, []scopeSpans{{scope{"trib"}, spans}}})
	}
	return out
}

func (x *exporter) span(id string, s span) spanJSON {
	at := func(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }
	out := spanJSON{TraceID: id, SpanID: s.id, ParentSpanID: s.parent, Name: s.name, Kind: kindInternal, Start: at(s.start), End: at(s.end)}
	about := s.attributes
	switch {
	case s.parent == "":
		out.Kind = kindServer
		about = append(about, attribute{"cicd.pipeline.action.name", "RUN"}, attribute{"cicd.pipeline.result", string(s.result)})
	case s.task:
		about = append(about, attribute{"cicd.pipeline.task.name", s.name}, attribute{"cicd.pipeline.task.run.id", s.id},
			attribute{"cicd.pipeline.task.run.result", string(s.result)}, attribute{"cicd.pipeline.task.run.url.full", x.link(s.run)})
	}
	if s.result == failure {
		out.Status = status{statusError, s.why}
		about = append(about, attribute{"error.type", "failure"})
	} else if s.why != "" {
		about = append(about, attribute{"trib.why", s.why})
	}
	out.Attributes = values(about)
	return out
}

func (x *exporter) link(run string) string {
	if x.page == "" || run == "" {
		return ""
	}
	return x.page + "/?show=" + url.QueryEscape("run "+run)
}

// tries is how often to send the same traces.
const tries = 5

func (x *exporter) send(ctx context.Context, all []trace) error {
	if len(all) == 0 {
		return nil
	}
	body, err := json.Marshal(x.encode(all))
	if err != nil {
		return err
	}
	pause := x.pause
	for try := 1; ; try++ {
		again, wait, err := x.post(ctx, body)
		if err == nil || !again || try == tries {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(max(wait, pause)):
		}
		pause *= 2
	}
}

// longestWait limits what a server can ask for.
const longestWait = time.Minute

// post also says whether it may work later, and how long the server wants to be left alone.
func (x *exporter) post(ctx context.Context, body []byte) (again bool, wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, x.url, bytes.NewReader(body))
	if err != nil {
		return false, 0, err
	}
	req.Header = x.headers.Clone()
	req.Header.Set("Content-Type", "application/json")
	res, err := x.client.Do(req)
	if err != nil {
		return true, 0, err
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	switch res.StatusCode {
	case http.StatusOK:
		var said struct {
			PartialSuccess struct {
				RejectedSpans json.Number `json:"rejectedSpans"`
				ErrorMessage  string      `json:"errorMessage"`
			} `json:"partialSuccess"`
		}
		if json.Unmarshal(answer, &said) == nil {
			if n := said.PartialSuccess.RejectedSpans; n != "" && n != "0" {
				return false, 0, fmt.Errorf("%s spans were refused: %s", n, said.PartialSuccess.ErrorMessage)
			}
		}
		return false, 0, nil
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		again, wait = true, min(time.Duration(max(seconds, 0))*time.Second, longestWait)
	}
	return again, wait, fmt.Errorf("the server answered %s: %s", res.Status, strings.TrimSpace(string(answer[:min(len(answer), 300)])))
}
