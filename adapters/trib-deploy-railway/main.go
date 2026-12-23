// Command trib-deploy-railway has Railway run a commit, for trib promote.
//
// It needs a project token for one environment, in TRIB_ADAPTER_RAILWAY_TOKEN, which
// Railway makes under a project's settings. The environment has to have the name of the
// stage, so that nothing goes to the wrong one. TRIB_ADAPTER_RAILWAY_SERVICES has the names
// of the services to deploy, in order: each has to run the commit before the next one
// starts. If trib watch is one of them, put it last.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

const api = "https://backboard.railway.com/graphql/v2"

// pinLimit keeps what comes after a deployment from holding up the news that it is done.
const pinLimit = 10 * time.Second

const (
	tokenVariable    = adapter.PrivatePrefix + "RAILWAY_TOKEN"
	servicesVariable = adapter.PrivatePrefix + "RAILWAY_SERVICES"
)

func main() {
	adapter.Deploy(func(ctx context.Context, req adapter.DeployRequest) (adapter.DeployAnswer, error) {
		r := railway{api: api, token: os.Getenv(tokenVariable)}
		services := strings.FieldsFunc(os.Getenv(servicesVariable), func(c rune) bool { return c == ',' || c == ' ' })
		if r.token == "" || len(services) == 0 {
			return adapter.DeployAnswer{}, fmt.Errorf("set %s to a project token of Railway, and %s to the services to deploy", tokenVariable, servicesVariable)
		}
		return r.deploy(ctx, req, services)
	})
}

type railway struct{ api, token string }

// ask sends a query. See https://docs.railway.com/integrations/api.
func (r railway) ask(ctx context.Context, query string, variables map[string]any, into any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.api, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Project-Access-Token", r.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	var answer struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return fmt.Errorf("Railway answered %s", res.Status)
	}
	if len(answer.Errors) > 0 {
		return errors.New("Railway says: " + answer.Errors[0].Message)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Railway answered %s", res.Status)
	}
	return json.Unmarshal(answer.Data, into)
}

type list[T any] struct{ Edges []struct{ Node T } }

type deployment struct {
	ID        string
	Status    string
	CreatedAt time.Time
	Meta      struct{ CommitHash string }
}

type place struct {
	ProjectID     string
	EnvironmentID string
	Environment   struct {
		Name             string
		ServiceInstances list[struct{ ServiceID, ServiceName string }]
	}
}

func (r railway) deploy(ctx context.Context, req adapter.DeployRequest, services []string) (a adapter.DeployAnswer, err error) {
	var here struct{ ProjectToken place }
	if err := r.ask(ctx, `query { projectToken { projectId environmentId environment { name
		serviceInstances(first: 100) { edges { node { serviceId serviceName } } } } } }`, nil, &here); err != nil {
		return a, err
	}
	at := here.ProjectToken
	if !strings.EqualFold(at.Environment.Name, req.Stage) {
		return a, fmt.Errorf("the token is for the environment %q, not for %q", at.Environment.Name, req.Stage)
	}
	ids := map[string]string{}
	for _, e := range at.Environment.ServiceInstances.Edges {
		ids[e.Node.ServiceName] = e.Node.ServiceID
	}
	for _, name := range services {
		if ids[name] == "" { // before anything is deployed
			return a, fmt.Errorf("%s has no service called %q", at.Environment.Name, name)
		}
	}
	for i, name := range services {
		var there struct{ Deployments list[deployment] }
		if err := r.ask(ctx, `query ($input: DeploymentListInput!) { deployments(input: $input, first: 20) {
			edges { node { id status createdAt meta } } } }`, map[string]any{"input": map[string]any{
			"projectId": at.ProjectID, "environmentId": at.EnvironmentID, "serviceId": ids[name]}}, &there); err != nil {
			return a, err
		}
		state, d := judge(there.Deployments, req)
		if state == "" {
			var started struct{ ServiceInstanceDeployV2 string }
			if err := r.ask(ctx, `mutation ($service: String!, $environment: String!, $commit: String!) {
				serviceInstanceDeployV2(serviceId: $service, environmentId: $environment, commitSha: $commit) }`, map[string]any{
				"service": ids[name], "environment": at.EnvironmentID, "commit": req.Commit}, &started); err != nil {
				return a, err
			}
			state, d = adapter.Deploying, deployment{ID: started.ServiceInstanceDeployV2, Status: "QUEUED"}
		}
		if state == adapter.Deployed {
			continue
		}
		a.State = state
		a.URL = fmt.Sprintf("https://railway.com/project/%s/service/%s?environmentId=%s&id=%s", at.ProjectID, ids[name], at.EnvironmentID, d.ID)
		a.Why = fmt.Sprintf("%s is %s", name, strings.ToLower(strings.ReplaceAll(d.Status, "_", " ")))
		if state == adapter.Failed && i > 0 {
			a.Why += fmt.Sprintf(", but %s already runs %.8s", strings.Join(services[:i], " and "), req.Commit)
		}
		return a, nil
	}
	a.State = adapter.Deployed
	var pinned []string
	for _, name := range services {
		pinned = append(pinned, ids[name])
	}
	if err := r.pin(ctx, at.EnvironmentID, pinned, req.Commit); err != nil {
		// It runs, and that is what was asked for.
		a.Why = fmt.Sprintf("a change to its settings in Railway may bring back an older commit, because the one saved there couldn't be updated: %v", err)
	}
	return a, nil
}

type object = map[string]any

// pin updates the commit that Railway has saved for services, without deploying anything.
// Deploying a commit doesn't do that, and Railway goes back to the saved one when somebody
// changes a setting. Services without one follow their branch, and are left alone.
func (r railway) pin(ctx context.Context, environment string, services []string, commit string) error {
	ctx, cancel := context.WithTimeout(ctx, pinLimit)
	defer cancel()
	var now struct {
		Environment struct {
			Config struct {
				Services map[string]struct{ Source struct{ CommitSha string } }
			}
		}
		EnvironmentStagedChanges struct {
			Status string
			Patch  object
		}
	}
	if err := r.ask(ctx, `query ($environment: String!) { environment(id: $environment) { config }
		environmentStagedChanges(environmentId: $environment) { status patch } }`, object{"environment": environment}, &now); err != nil {
		return err
	}
	change := object{}
	for _, id := range services {
		if saved := now.Environment.Config.Services[id].Source.CommitSha; saved != "" && saved != commit {
			change[id] = object{"source": object{"commitSha": commit}}
		}
	}
	if len(change) == 0 {
		return nil
	}
	// Railway only applies everything that is staged, and that can be somebody's unfinished work.
	if staged := now.EnvironmentStagedChanges; staged.Status != "COMMITTED" && !only(staged.Patch, change) {
		return errors.New("other changes are staged there")
	}
	var stage struct{ EnvironmentStageChanges struct{ Patch object } }
	if err := r.ask(ctx, `mutation ($environment: String!, $input: EnvironmentConfig!) {
		environmentStageChanges(environmentId: $environment, input: $input, merge: true) { patch } }`,
		object{"environment": environment, "input": object{"services": change}}, &stage); err != nil {
		return err
	}
	if !only(stage.EnvironmentStageChanges.Patch, change) {
		return errors.New("somebody else staged changes at the same time")
	}
	var applied struct{ EnvironmentPatchCommitStaged string }
	return r.ask(ctx, `mutation ($environment: String!, $message: String) {
		environmentPatchCommitStaged(environmentId: $environment, commitMessage: $message, skipDeploys: true) }`,
		object{"environment": environment, "message": fmt.Sprintf("trib promoted %.8s", commit)}, &applied)
}

// only says whether a patch has nothing but the sources of the services in change.
func only(patch, change object) bool {
	for key, value := range patch {
		services, _ := value.(object)
		if key != "services" || services == nil {
			if !empty(value) {
				return false
			}
			continue
		}
		for id, value := range services {
			service, _ := value.(object)
			for key, value := range service {
				if !(key == "source" && change[id] != nil) && !empty(value) {
					return false
				}
			}
			if service == nil {
				return false // null takes the service away
			}
		}
	}
	return true
}

// empty says whether part of a patch changes nothing. Null does, because it takes things away.
func empty(value any) bool {
	o, ok := value.(object)
	for _, v := range o {
		ok = ok && empty(v)
	}
	return ok
}

// judge says how far a service has got with a commit, or nothing if somebody has to start
// that. The deployments are newest first.
func judge(all list[deployment], req adapter.DeployRequest) (state string, d deployment) {
	for i, e := range all.Edges {
		d = e.Node
		if i == 0 && d.Meta.CommitHash == "" && !d.CreatedAt.Before(req.Since) {
			return adapter.Deploying, d // it may well be this, and Railway doesn't say yet
		}
		if d.Meta.CommitHash != req.Commit || d.CreatedAt.Before(req.Since) {
			continue
		}
		switch d.Status {
		case "SUCCESS", "SLEEPING":
			return adapter.Deployed, d
		case "FAILED", "CRASHED", "REMOVED", "REMOVING", "SKIPPED":
			return adapter.Failed, d
		}
		return adapter.Deploying, d
	}
	// Nothing was started for this, but it may run there anyway.
	if len(all.Edges) > 0 {
		if d = all.Edges[0].Node; d.Meta.CommitHash == req.Commit && (d.Status == "SUCCESS" || d.Status == "SLEEPING") {
			return adapter.Deployed, d
		}
	}
	return "", deployment{}
}
