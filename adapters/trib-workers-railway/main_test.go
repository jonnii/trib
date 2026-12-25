package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestWorkers(t *testing.T) {
	regions, status, deployments, changes := `{"us-east": {"numReplicas": 1}, "us-west": null}`, "SUCCESS", 1, []string{}
	drain := 0
	itself, refuses := false, false // whether Railway starts it again by itself, or not at all
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Query     string
			Variables struct{ Input json.RawMessage }
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &q); err != nil {
			t.Error(err)
		}
		switch {
		case strings.Contains(q.Query, "projectToken"):
			fmt.Fprint(w, `{"data": {"projectToken": {"projectId": "p", "environmentId": "e", "environment": {"name": "production", "serviceInstances": {"edges": [
				{"node": {"serviceId": "s-worker", "serviceName": "worker"}}]}}}}}`)
		case strings.Contains(q.Query, "serviceInstanceUpdate("):
			changes = append(changes, string(q.Variables.Input))
			if itself {
				deployments++
			}
			fmt.Fprint(w, `{"data": {"serviceInstanceUpdate": true}}`)
		case strings.Contains(q.Query, "serviceInstanceRedeploy("):
			if refuses {
				fmt.Fprint(w, `{"errors": [{"message": "not now"}]}`)
				return
			}
			changes = append(changes, "again")
			deployments++
			fmt.Fprint(w, `{"data": {"serviceInstanceRedeploy": true}}`)
		case strings.Contains(q.Query, "deployments("):
			fmt.Fprintf(w, `{"data": {"deployments": {"edges": [{"node": {"id": "d%d", "status": %q}}]}}}`, deployments, status)
		default:
			fmt.Fprintf(w, `{"data": {"environment": {"config": {"services": {"s-worker": {"deploy": {"drainingSeconds": %d, "multiRegionConfig": %s}}}}}}}`, drain, regions)
		}
	}))
	defer srv.Close()
	r := railway{API: srv.URL, Token: "token"}
	ask := func(want, have int, did ...string) {
		t.Helper()
		changes = nil
		if a, err := r.workers(context.Background(), want, "worker"); err != nil || a.Have != have || a.CanDrain != (drain == 600) || !slices.Equal(changes, did) {
			t.Errorf("%+v, %v; want %d. It did %q", a, err, have, changes)
		}
	}
	one, two := `{"multiRegionConfig":{"us-east":{"numReplicas":1}}}`, `{"multiRegionConfig":{"us-east":{"numReplicas":2}}}`
	ask(1, 1)
	ask(0, 1) // it can't go lower
	drain = 10
	ask(1, 1)
	drain = 600
	ask(1, 1) // the watcher learns it can shrink a busy pool before the first resize
	ask(2, 2, two, "again")
	itself = true
	ask(2, 2, two)
	itself = false
	status = "BUILDING"
	ask(2, 1) // that comes first
	status = "SUCCESS"

	refuses, changes = true, nil
	if _, err := r.workers(context.Background(), 2, "worker"); err == nil || !slices.Equal(changes, []string{two, one}) {
		t.Errorf("%v; want it to set the number back, and it did %q", err, changes)
	}
	refuses, changes = false, nil
	if _, err := r.workers(context.Background(), 2, "other"); err == nil {
		t.Error("there is no such service")
	}
	regions = `{"us-east": {"numReplicas": 1}, "us-west": {"numReplicas": 1}}`
	if _, err := r.workers(context.Background(), 3, "worker"); err == nil || len(changes) > 0 {
		t.Errorf("it chose a region: %v", err)
	}
}
