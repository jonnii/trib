package engine

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

func TestDeploymentObservation(t *testing.T) {
	offline := errors.New("offline")
	done := adapter.DeployAnswer{State: adapter.Deployed, Why: "ready", URL: "build"}
	at := time.Unix(123, 0).UTC()
	for _, tc := range []struct {
		name        string
		started     bool
		observation deploymentObservation
		state       PromotionState
		why         string
	}{
		{"silence at limit", false, deploymentObservation{deployErr: offline, waited: silentLimit}, PromotionStateDeploying, "offline"},
		{"silence past limit", false, deploymentObservation{deployErr: offline, waited: silentLimit + 1}, PromotionStateFailed, "offline"},
		{"already started", true, deploymentObservation{deployErr: offline, waited: deployLimit}, PromotionStateDeploying, "offline"},
		{"deployment timed out", true, deploymentObservation{deployErr: offline, waited: deployLimit + 1}, PromotionStateFailed, "it took more than 30m0s: offline"},
		{"no detail", false, deploymentObservation{answer: adapter.DeployAnswer{State: adapter.Deploying}, waited: deployLimit + 1}, PromotionStateFailed, "it took more than 30m0s"},
		{"adapter failed", false, deploymentObservation{answer: adapter.DeployAnswer{State: adapter.Failed, Why: "build failed"}, waited: deployLimit + 1}, PromotionStateFailed, "build failed"},
		{"unverified", false, deploymentObservation{answer: done, runningErr: offline}, PromotionStateDeploying, "offline"},
		{"mismatch", false, deploymentObservation{adapter: "test", answer: done, running: "old"}, PromotionStateDeploying, "test says it is there, but the environment says that it runs old"},
		{"confirmed even after deadline", false, deploymentObservation{answer: done, running: "new", waited: deployLimit + 1}, PromotionStateDone, "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Promotion{Commit: "new", State: PromotionStateDeploying, Started: tc.started, URL: "previous"}
			got := p.observed(tc.observation, at)
			want := p
			want.State, want.Why = tc.state, tc.why
			if tc.observation.deployErr == nil {
				want.Started, want.URL = true, tc.observation.answer.URL
			}
			if want.State != PromotionStateDeploying {
				want.Ended = &at
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}
