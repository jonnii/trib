package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "github.com/jonnii/trib/adapters/internal/railway"
)

func TestWorkers(t *testing.T) {
	regions, changes := `{"us-east": {"numReplicas": 1}, "us-west": null}`, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Query     string
			Variables struct{ Patch json.RawMessage }
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &q); err != nil {
			t.Error(err)
		}
		switch {
		case strings.Contains(q.Query, "projectToken"):
			fmt.Fprint(w, `{"data": {"projectToken": {"projectId": "p", "environmentId": "e", "environment": {"name": "production", "serviceInstances": {"edges": [
				{"node": {"serviceId": "s-worker", "serviceName": "worker"}}]}}}}}`)
		case strings.Contains(q.Query, "environmentPatchCommit"):
			changes = append(changes, string(q.Variables.Patch))
			fmt.Fprint(w, `{"data": {"environmentPatchCommit": "workflow"}}`)
		default:
			fmt.Fprintf(w, `{"data": {"environment": {"config": {"services": {"s-worker": {"deploy": {"multiRegionConfig": %s}}}}}}}`, regions)
		}
	}))
	defer srv.Close()
	r := railway{api.Client{API: srv.URL, Token: "token"}}
	ask := func(want, have int) {
		t.Helper()
		if a, err := r.workers(context.Background(), want, "worker"); err != nil || a.Have != have {
			t.Errorf("%+v, %v; want %d", a, err, have)
		}
	}
	ask(1, 1)
	ask(0, 1) // it can't go lower
	if len(changes) > 0 {
		t.Errorf("changed %v for nothing", changes)
	}
	ask(2, 2)
	if len(changes) != 1 || changes[0] != `{"services":{"s-worker":{"deploy":{"multiRegionConfig":{"us-east":{"numReplicas":2}}}}}}` {
		t.Errorf("changed %v", changes)
	}
	if _, err := r.workers(context.Background(), 2, "other"); err == nil {
		t.Error("there is no such service")
	}
	regions = `{"us-east": {"numReplicas": 1}, "us-west": {"numReplicas": 1}}`
	if _, err := r.workers(context.Background(), 3, "worker"); err == nil || len(changes) != 1 {
		t.Errorf("it chose a region: %v", err)
	}
}
