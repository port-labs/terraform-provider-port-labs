package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
)

// requestTimeout is above the 60s timeout of Port's gateway, so that its answer arrives first.
const requestTimeout = 90 * time.Second

type portAPI struct {
	client       *cli.PortClient
	clientID     string
	clientSecret string
}

type blueprint struct {
	Identifier string     `json:"identifier"`
	CreatedAt  *time.Time `json:"createdAt"`
}

type apiError struct {
	status  int
	name    string
	message string
}

func (e *apiError) Error() string {
	return oneLine(fmt.Sprintf("HTTP %d %s %s", e.status, e.name, e.message))
}

func hasStatus(err error, status int) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.status == status
}

func hasDependents(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.status == http.StatusUnprocessableEntity && apiErr.name == "has_dependents"
}

// oneLine keeps API text on the line it is printed on, so it cannot start a GitHub workflow command.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func newPortAPI(baseURL, clientID, clientSecret string) (*portAPI, error) {
	client, err := cli.New(baseURL)
	if err != nil {
		return nil, err
	}
	client.Client.SetTimeout(requestTimeout)
	return &portAPI{client: client, clientID: clientID, clientSecret: clientSecret}, nil
}

func (p *portAPI) login(ctx context.Context) error {
	if _, err := p.client.Authenticate(ctx, p.clientID, p.clientSecret); err != nil {
		// The error is dropped because it can hold the login response.
		return errors.New("could not log in to Port, check PORT_CLIENT_ID and PORT_CLIENT_SECRET")
	}
	return nil
}

func (p *portAPI) call(ctx context.Context, method, path string, result any) error {
	response, err := p.client.Client.R().SetContext(ctx).Execute(method, path)
	if err == nil && response.StatusCode() == http.StatusUnauthorized {
		p.client.Client.SetAuthToken("")
		if err := p.login(ctx); err != nil {
			return err
		}
		response, err = p.client.Client.R().SetContext(ctx).Execute(method, path)
	}
	if err != nil {
		return errors.New(oneLine(err.Error()))
	}
	if !response.IsSuccess() {
		var body struct{ Error, Message string }
		_ = json.Unmarshal(response.Body(), &body)
		return &apiError{status: response.StatusCode(), name: body.Error, message: body.Message}
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(response.Body(), result)
}

func (p *portAPI) organizationID(ctx context.Context) (string, error) {
	var body struct{ Organization struct{ ID string } }
	err := p.call(ctx, http.MethodGet, "/v1/organization", &body)
	return body.Organization.ID, err
}

func (p *portAPI) blueprints(ctx context.Context) ([]blueprint, error) {
	var body struct{ Blueprints []blueprint }
	if err := p.call(ctx, http.MethodGet, "/v1/blueprints", &body); err != nil {
		return nil, err
	}
	if body.Blueprints == nil {
		return nil, errors.New("the response has no blueprints")
	}
	return body.Blueprints, nil
}

func (p *portAPI) roleCount(ctx context.Context) (int, error) {
	var body struct{ Roles []struct{} }
	if err := p.call(ctx, http.MethodGet, "/v1/roles", &body); err != nil {
		return 0, err
	}
	if body.Roles == nil {
		return 0, errors.New("the response has no roles")
	}
	return len(body.Roles), nil
}

func (p *portAPI) deleteBlueprint(ctx context.Context, identifier string) error {
	err := p.call(ctx, http.MethodDelete, "/v1/blueprints/"+identifier, nil)
	if hasStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

// deleteBlueprintWithEntities waits until the blueprint is gone, because Port deletes it only after
// the migration that deletes its entities is completed.
func (p *portAPI) deleteBlueprintWithEntities(ctx context.Context, identifier string, pollInterval, timeout time.Duration) error {
	var started struct{ MigrationID string }
	err := p.call(ctx, http.MethodDelete, "/v1/blueprints/"+identifier+"/all-entities?delete_blueprint=true", &started)
	if hasStatus(err, http.StatusNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		if err := p.call(ctx, http.MethodGet, "/v1/blueprints/"+identifier, nil); hasStatus(err, http.StatusNotFound) {
			return nil
		}
		var body struct{ Migration struct{ Status string } }
		err := p.call(ctx, http.MethodGet, "/v1/migrations/"+url.PathEscape(started.MigrationID), &body)
		if status := body.Migration.Status; err == nil && (status == consts.Failure || status == consts.Cancelled) {
			return fmt.Errorf("the deletion of its entities ended with status %s", status)
		}
		select {
		case <-ctx.Done():
			return errors.New("the deletion of its entities is still pending")
		case <-time.After(pollInterval):
		}
	}
}
