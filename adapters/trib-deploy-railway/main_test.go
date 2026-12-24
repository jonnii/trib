package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	api "github.com/jonnii/trib/adapters/internal/railway"
)

// fake has the parts of Railway's API that matter. Its services are page and watcher.
type fake struct {
	railway
	deployments map[string][]string // by service, newest first
	started     []string
	saved       map[string]string // the commit Railway has for a service, if any
	staged      string            // what somebody else has staged
	meanwhile   string            // what they stage after trib looked
	next        map[string]string // what trib staged
	refuses     bool              // to apply it
	applied     int
}

func newFake(t *testing.T) *fake {
	f := &fake{deployments: map[string][]string{}, saved: map[string]string{}, next: map[string]string{}, staged: `{}`}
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
		var stage struct {
			Variables struct {
				Input struct {
					Services map[string]struct{ Source struct{ CommitSha string } }
				}
			}
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &q); err != nil {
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
		case strings.Contains(q.Query, "environmentStagedChanges"):
			var services []string
			for id, commit := range f.saved {
				services = append(services, fmt.Sprintf(`%q: {"source": {"repo": "o/r", "commitSha": %q}}`, id, commit))
			}
			fmt.Fprintf(w, `{"data": {"environment": {"config": {"services": {%s}}}, "environmentStagedChanges": {"status": "STAGED", "patch": %s}}}`,
				strings.Join(services, ","), f.staged)
		case strings.Contains(q.Query, "environmentStageChanges"):
			if err := json.Unmarshal(body, &stage); err != nil {
				t.Error(err)
			}
			var services []string
			for id, s := range stage.Variables.Input.Services {
				f.next[id] = s.Source.CommitSha
				services = append(services, fmt.Sprintf(`%q: {"source": {"commitSha": %q}}`, id, s.Source.CommitSha))
			}
			fmt.Fprintf(w, `{"data": {"environmentStageChanges": {"patch": {"services": {%s}%s}}}}`, strings.Join(services, ","), f.meanwhile)
		case strings.Contains(q.Query, "environmentPatchCommitStaged"):
			if !strings.Contains(q.Query, "skipDeploys: true") {
				t.Error("this would deploy")
			}
			if f.refuses {
				fmt.Fprint(w, `{"errors": [{"message": "Not Authorized"}]}`)
				return
			}
			f.applied++
			maps.Copy(f.saved, f.next)
			fmt.Fprint(w, `{"data": {"environmentPatchCommitStaged": "workflow"}}`)
		default:
			f.started = append(f.started, q.Variables.Service)
			f.add(q.Variables.Service, q.Variables.Commit, "BUILDING", time.Now())
			fmt.Fprint(w, `{"data": {"serviceInstanceDeployV2": "new"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	f.railway = railway{api.Client{API: srv.URL, Token: "token"}}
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
	f.Token = "wrong"
	if _, err := f.deploy(context.Background(), adapter.DeployRequest{Stage: "production"}, []string{"page"}); err == nil || !strings.Contains(err.Error(), "Not Authorized") {
		t.Errorf("err = %v", err)
	}
	if len(f.started) > 0 {
		t.Errorf("started %v", f.started)
	}
}

func TestRailwaySavesWhatRuns(t *testing.T) {
	for name, c := range map[string]struct {
		saved, staged, meanwhile string
		refuses                  bool
		want, why                string
		applied                  int
	}{
		"older":            {saved: "old", want: "new", applied: 1},
		"the same":         {saved: "new", want: "new"},
		"follows main":     {saved: ""},
		"left by trib":     {saved: "old", staged: `{"services": {"s-page": {"source": {"commitSha": "other"}}}}`, want: "new", applied: 1},
		"somebody's":       {saved: "old", staged: `{"services": {"s-page": {"deploy": {"startCommand": "x"}}}}`, want: "old", why: "other changes are staged"},
		"a removal":        {saved: "old", staged: `{"services": {"s-other": null}}`, want: "old", why: "other changes are staged"},
		"a variable":       {saved: "old", staged: `{"sharedVariables": {"A": null}}`, want: "old", why: "other changes are staged"},
		"at the same time": {saved: "old", meanwhile: `, "sharedVariables": {"A": {"value": "b"}}`, want: "old", why: "at the same time"},
		"not allowed":      {saved: "old", refuses: true, want: "old", why: "Not Authorized"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			if c.staged != "" {
				f.staged = c.staged
			}
			f.saved["s-page"], f.meanwhile, f.refuses = c.saved, c.meanwhile, c.refuses
			f.add("s-page", "new", "SUCCESS", time.Now())
			a, err := f.deploy(context.Background(), adapter.DeployRequest{Stage: "production", Commit: "new", Since: time.Now().Add(-time.Minute)}, []string{"page"})
			if err != nil || a.State != "deployed" || !strings.Contains(a.Why, c.why) || (c.why == "") != (a.Why == "") {
				t.Errorf("%+v, %v; want %q", a, err, c.why)
			}
			if f.saved["s-page"] != c.want || f.applied != c.applied || len(f.started) > 0 {
				t.Errorf("saved %q, applied %d times, started %v; want %q, %d", f.saved["s-page"], f.applied, f.started, c.want, c.applied)
			}
		})
	}
}

func TestWhatRuns(t *testing.T) {
	f := newFake(t)
	f.add("s-page", "old", "REMOVED", time.Now())
	f.add("s-page", "new", "SUCCESS", time.Now())
	f.add("s-page", "newer", "BUILDING", time.Now())
	a, err := f.running(context.Background(), adapter.RunningRequest{Stage: "production"}, []string{"page", "watcher"})
	if err != nil || len(a.Services) != 1 || a.Services[0] != (adapter.Service{Name: "page", Commit: "new"}) {
		t.Errorf("%+v, %v", a, err)
	}
	if _, err := f.running(context.Background(), adapter.RunningRequest{Stage: "staging"}, []string{"page"}); err == nil {
		t.Error("it answers for another environment")
	}
}

func TestResumeWatcherDeployment(t *testing.T) {
	f := newFake(t)
	now := time.Now()
	req := adapter.DeployRequest{Stage: "production", Commit: "new", Since: now}
	f.add("s-page", "new", "SUCCESS", now.Add(-time.Hour))
	for _, status := range []string{"QUEUED", "BUILDING", "DEPLOYING", "FAILED"} {
		f.add("s-watcher", "new", status, now.Add(-time.Minute))
		a, err := f.deploy(t.Context(), req, []string{"page", "watcher"})
		if err != nil || a.State != adapter.Deploying || (status != "FAILED" && len(f.started) > 0) {
			t.Fatalf("%s: %+v, %v, started %v", status, a, err, f.started)
		}
	}
	if len(f.started) != 1 || f.started[0] != "s-watcher" {
		t.Fatalf("retry: %v", f.started)
	}
}
