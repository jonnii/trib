package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

// fake has the parts of Railway's API that matter. Its services are page and watcher.
type fake struct {
	railway
	deployments map[string][]string // by service, newest first
	started     []string
}

func newFake(t *testing.T) *fake {
	f := &fake{deployments: map[string][]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Project-Access-Token") != "token" {
			fmt.Fprint(w, `{"errors": [{"message": "Not Authorized"}]}`)
			return
		}
		var q struct {
			Query     string
			Variables struct {
				Input           struct{ ServiceID string }
				Service, Commit string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
		}
		switch {
		case strings.Contains(q.Query, "projectToken"):
			fmt.Fprint(w, `{"data": {"projectToken": {"projectId": "p", "environmentId": "e", "environment": {"name": "production", "serviceInstances": {"edges": [
				{"node": {"serviceId": "s-page", "serviceName": "page"}}, {"node": {"serviceId": "s-watcher", "serviceName": "watcher"}}]}}}}}`)
		case strings.Contains(q.Query, "deployments"):
			var nodes []string
			for _, d := range f.deployments[q.Variables.Input.ServiceID] {
				nodes = append(nodes, `{"node": `+d+`}`)
			}
			fmt.Fprintf(w, `{"data": {"deployments": {"edges": [%s]}}}`, strings.Join(nodes, ","))
		default:
			f.started = append(f.started, q.Variables.Service)
			f.add(q.Variables.Service, q.Variables.Commit, "BUILDING", time.Now())
			fmt.Fprint(w, `{"data": {"serviceInstanceDeployV2": "new"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	f.railway = railway{srv.URL, "token"}
	return f
}

func (f *fake) add(service, commit, status string, at time.Time) {
	d := fmt.Sprintf(`{"id": "d", "status": %q, "createdAt": %q, "meta": {"commitHash": %q, "repo": "o/r"}}`, status, at.Format(time.RFC3339Nano), commit)
	f.deployments[service] = append([]string{d}, f.deployments[service]...)
}

func TestServicesAreDeployedInOrder(t *testing.T) {
	f := newFake(t)
	asked := time.Now().Add(-time.Minute)
	for _, s := range []string{"s-page", "s-watcher"} {
		f.add(s, "new", "FAILED", asked.Add(-time.Hour)) // somebody tried before
		f.add(s, "old", "SUCCESS", asked.Add(-time.Minute))
	}
	want := func(state, why string, started int) {
		t.Helper()
		a, err := f.deploy(context.Background(), adapter.DeployRequest{Stage: "production", Commit: "new", Since: asked}, []string{"page", "watcher"})
		if err != nil || a.State != state || a.Why != why || len(f.started) != started {
			t.Fatalf("%+v, %v, started %v; want %s, %q", a, err, f.started, state, why)
		}
	}
	want("deploying", "page is queued", 1)
	want("deploying", "page is building", 1)
	f.add("s-page", "new", "SUCCESS", time.Now())
	want("deploying", "watcher is queued", 2)
	want("deploying", "watcher is building", 2)
	f.add("s-watcher", "new", "CRASHED", time.Now())
	want("failed", "watcher is crashed, but page already runs new", 2)
	f.add("s-watcher", "new", "SUCCESS", time.Now())
	want("deployed", "", 2)
}

func TestWhatRunsAlreadyIsLeftAlone(t *testing.T) {
	f := newFake(t)
	f.add("s-page", "new", "SUCCESS", time.Now().Add(-time.Hour))
	a, err := f.deploy(context.Background(), adapter.DeployRequest{Stage: "production", Commit: "new", Since: time.Now()}, []string{"page"})
	if err != nil || a.State != "deployed" || len(f.started) > 0 {
		t.Errorf("%+v, %v, started %v", a, err, f.started)
	}
	// Not if something else came after it.
	f.add("s-page", "other", "SUCCESS", time.Now().Add(-time.Minute))
	a, err = f.deploy(context.Background(), adapter.DeployRequest{Stage: "production", Commit: "new", Since: time.Now()}, []string{"page"})
	if err != nil || a.State != "deploying" || len(f.started) != 1 {
		t.Errorf("%+v, %v, started %v", a, err, f.started)
	}
}

func TestNothingIsDeployedToTheWrongPlace(t *testing.T) {
	f := newFake(t)
	for _, c := range []struct{ stage, services, want string }{
		{"staging", "page", `the token is for the environment "production"`},
		{"production", "page,wacher", `no service called "wacher"`},
	} {
		_, err := f.deploy(context.Background(), adapter.DeployRequest{Stage: c.stage, Commit: "new"}, strings.Split(c.services, ","))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("err = %v, want %s", err, c.want)
		}
	}
	f.token = "wrong"
	if _, err := f.deploy(context.Background(), adapter.DeployRequest{Stage: "production"}, []string{"page"}); err == nil || !strings.Contains(err.Error(), "Not Authorized") {
		t.Errorf("err = %v", err)
	}
	if len(f.started) > 0 {
		t.Errorf("started %v", f.started)
	}
}
