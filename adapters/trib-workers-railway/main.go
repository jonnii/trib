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

	"github.com/jonnii/trib/adapter"
	api "github.com/jonnii/trib/adapters/internal/railway"
)

const serviceVariable = adapter.PrivatePrefix + "RAILWAY_WORKER"

func main() {
	adapter.Workers(func(ctx context.Context, req adapter.WorkersRequest) (adapter.WorkersAnswer, error) {
		r, service := railway{api.New()}, os.Getenv(serviceVariable)
		if r.Token == "" || service == "" {
			return adapter.WorkersAnswer{}, fmt.Errorf("set %s to a project token of Railway, and %s to the service that runs trib work", api.TokenVariable, serviceVariable)
		}
		return r.workers(ctx, req.Want, service)
	})
}

type railway struct{ api.Client }

type object = map[string]any

// workers changes the number of replicas, if it has to. Railway can also deploy the newest
// commit when it applies that, although its docs say that it doesn't.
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
	for name, there := range now.Environment.Config.Services[id].Deploy.MultiRegionConfig {
		if there == nil {
			continue
		}
		if region != "" {
			return a, fmt.Errorf("%s runs in several regions, and it isn't clear in which one there should be more or fewer", service)
		}
		region, a.Have = name, there.NumReplicas
	}
	if region == "" {
		return a, fmt.Errorf("Railway doesn't say in which region %s runs", service)
	}
	if want < 1 {
		want, a.Why = 1, "Railway keeps at least one"
	}
	if want == a.Have {
		return a, nil
	}
	// This applies the change alone, and leaves what somebody has staged as it is.
	var applied struct{ EnvironmentPatchCommit string }
	if err := r.Ask(ctx, `mutation ($environment: String!, $patch: EnvironmentConfig!, $message: String) {
		environmentPatchCommit(environmentId: $environment, patch: $patch, commitMessage: $message) }`,
		object{"environment": at.EnvironmentID, "message": fmt.Sprintf("trib wants %d of %s", want, service),
			"patch": object{"services": object{id: object{"deploy": object{"multiRegionConfig": object{region: object{"numReplicas": want}}}}}}}, &applied); err != nil {
		return a, err
	}
	if applied.EnvironmentPatchCommit == "" {
		return a, errors.New("Railway didn't say that it changed the number")
	}
	a.Have = want
	return a, nil
}
