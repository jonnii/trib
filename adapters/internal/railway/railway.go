// Package railway is what the adapters for Railway need of its API.
package railway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/jonnii/trib/adapter"
)

// TokenVariable has a project token, which works for one environment.
const TokenVariable = adapter.PrivatePrefix + "RAILWAY_TOKEN"

// Client asks the API. See https://docs.railway.com/integrations/api.
type Client struct{ API, Token string }

// New returns a client with the token from the environment, which may be empty.
func New() Client {
	return Client{"https://backboard.railway.com/graphql/v2", os.Getenv(TokenVariable)}
}

// Ask sends a query.
func (c Client) Ask(ctx context.Context, query string, variables map[string]any, into any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.API, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Project-Access-Token", c.Token)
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
		return fmt.Errorf("unexpected response from Railway: %s", res.Status)
	}
	if len(answer.Errors) > 0 {
		return errors.New("Railway says: " + answer.Errors[0].Message)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected response from Railway: %s", res.Status)
	}
	return json.Unmarshal(answer.Data, into)
}

// List is how the API returns several things.
type List[T any] struct{ Edges []struct{ Node T } }

// Place is the environment that a token is for.
type Place struct {
	ProjectID, EnvironmentID string
	Environment              string            // its name
	Services                 map[string]string // their IDs, by name
}

// Place finds that out.
func (c Client) Place(ctx context.Context) (Place, error) {
	var here struct {
		ProjectToken struct {
			ProjectID     string
			EnvironmentID string
			Environment   struct {
				Name             string
				ServiceInstances List[struct{ ServiceID, ServiceName string }]
			}
		}
	}
	err := c.Ask(ctx, `query { projectToken { projectId environmentId environment { name
		serviceInstances(first: 100) { edges { node { serviceId serviceName } } } } } }`, nil, &here)
	at := here.ProjectToken
	p := Place{at.ProjectID, at.EnvironmentID, at.Environment.Name, map[string]string{}}
	for _, e := range at.Environment.ServiceInstances.Edges {
		p.Services[e.Node.ServiceName] = e.Node.ServiceID
	}
	return p, err
}
