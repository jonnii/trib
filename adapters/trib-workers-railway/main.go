// Command trib-workers-railway has Railway run as many replicas of a service as trib wants
// workers.
//
// It needs a project token for one environment, in TRIB_ADAPTER_RAILWAY_TOKEN, and the name of
// the service that runs `trib work`, in TRIB_ADAPTER_RAILWAY_WORKER.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	api "github.com/jonnii/trib/adapters/internal/railway"
)

const serviceVariable = adapter.PrivatePrefix + "RAILWAY_WORKER"

func main() {
	adapter.Workers(func(ctx context.Context, req adapter.WorkersRequest) (adapter.WorkersAnswer, error) {
		r, service := railway{api.New(), 5 * time.Second}, os.Getenv(serviceVariable)
		if r.Token == "" || service == "" {
			return adapter.WorkersAnswer{}, fmt.Errorf("set %s to a project token of Railway, and %s to the service that runs trib work", api.TokenVariable, serviceVariable)
		}
		return r.workers(ctx, req.Want, service)
	})
}

type railway struct {
	api.Client
	settle time.Duration // how long Railway gets to act on a change
}

type object = map[string]any

// workers changes the number of replicas, if it has to. It doesn't commit a change to the
// environment, although Railway's own tool does, because Railway then deploys the newest commit
// of the branch, even for a service that is pinned to another one. Here, the last deployment
// starts again with another number of replicas. The old ones get as long as the service's
// draining time to finish what they run.
func (r railway) workers(ctx context.Context, want int, service string) (a adapter.WorkersAnswer, err error) {
	at, err := r.Place(ctx)
	if err != nil {
		return a, err
	}
	id := at.Services[service]
	if id == "" {
		return a, fmt.Errorf("%s has no service called %q", at.Environment, service)
	}
	var now struct {
		Environment struct {
			Config struct {
				Services map[string]struct {
					Deploy struct {
						DrainingSeconds   int
						MultiRegionConfig map[string]*struct{ NumReplicas int }
					}
				}
			}
		}
	}
	if err := r.Ask(ctx, `query ($environment: String!) { environment(id: $environment) { config } }`,
		object{"environment": at.EnvironmentID}, &now); err != nil {
		return a, err
	}
	region := ""
	deploy := now.Environment.Config.Services[id].Deploy
	// Resizing replaces even the busy replicas. Only opt in with at least
	// the ten-minute grace period recommended for workers.
	a.CanDrain = deploy.DrainingSeconds >= 600
	for name, there := range deploy.MultiRegionConfig {
		if there == nil {
			continue
		}
		if region != "" {
			return a, fmt.Errorf("%s runs in several regions, and it isn't clear in which one there should be more or fewer", service)
		}
		region, a.Have = name, there.NumReplicas
	}
	if region == "" {
		return a, fmt.Errorf("no region reported by Railway for %s", service)
	}
	if want < 1 {
		want, a.Why = 1, "Railway keeps at least one"
	}
	if want == a.Have {
		return a, nil
	}
	before, err := r.last(ctx, at, id)
	if err != nil {
		return a, err
	}
	switch before.Status {
	case "SUCCESS":
	case "":
		return a, fmt.Errorf("%s was never deployed", service)
	default: // such as when somebody promotes another commit
		a.Why = fmt.Sprintf("the last deployment of %s is %s, so its number stays", service, strings.ToLower(before.Status))
		return a, nil
	}
	set := func(n int) error {
		var changed struct{ ServiceInstanceUpdate bool }
		err := r.Ask(ctx, `mutation ($service: String!, $environment: String!, $input: ServiceInstanceUpdateInput!) {
			serviceInstanceUpdate(serviceId: $service, environmentId: $environment, input: $input) }`, object{
			"service": id, "environment": at.EnvironmentID,
			"input": object{"multiRegionConfig": object{region: object{"numReplicas": n}}}}, &changed)
		if err == nil && !changed.ServiceInstanceUpdate {
			err = errors.New("no confirmation from Railway that it changed the number")
		}
		return err
	}
	if err := set(want); err != nil {
		return a, err
	}
	// Railway may start the deployment again by itself.
	select {
	case <-time.After(r.settle):
	case <-ctx.Done():
		return a, ctx.Err()
	}
	after, err := r.last(ctx, at, id)
	if err != nil {
		return a, err
	}
	if after.ID == before.ID {
		var started struct{ ServiceInstanceRedeploy bool }
		if err := r.Ask(ctx, `mutation ($service: String!, $environment: String!) {
			serviceInstanceRedeploy(serviceId: $service, environmentId: $environment) }`,
			object{"service": id, "environment": at.EnvironmentID}, &started); err != nil {
			return a, errors.Join(err, set(a.Have)) // so that the next time tries again
		}
	}
	a.Have = want
	return a, nil
}

type deployment struct{ ID, Status string }

// last returns the newest deployment of a service, or nothing if there is none.
func (r railway) last(ctx context.Context, at api.Place, service string) (d deployment, err error) {
	var there struct{ Deployments api.List[deployment] }
	err = r.Ask(ctx, `query ($input: DeploymentListInput!) { deployments(input: $input, first: 1) {
		edges { node { id status } } } }`, object{"input": object{
		"projectId": at.ProjectID, "environmentId": at.EnvironmentID, "serviceId": service}}, &there)
	if err == nil && len(there.Deployments.Edges) > 0 {
		d = there.Deployments.Edges[0].Node
	}
	return d, err
}
