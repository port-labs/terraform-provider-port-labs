// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Acceptance-test fixtures for port_aggregation_properties. They only read and PATCH blueprints: creating and
// deleting the fixture blueprints uses the shared CreateBlueprint and DeleteBlueprint (blueprint_fixture.go).

// AggregationPropertiesFixtureRelate makes target a child of source: it PATCHes the target blueprint with a
// relation `parent` to source and the properties `size` (number) and `name` (string) that the aggregation
// methods read. Port requires the target of an aggregation to be related to the source blueprint.
func (c *Client) AggregationPropertiesFixtureRelate(ctx context.Context, source, target string) error {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(target))
	body := map[string]any{
		"schema": map[string]any{"properties": map[string]any{
			"size": map[string]any{"type": "number", "title": "Size"},
			"name": map[string]any{"type": "string", "title": "Name"},
		}},
		"relations": map[string]any{
			"parent": map[string]any{"target": source, "many": false, "required": false},
		},
	}
	_, err := c.aggregationPropertiesRequest(ctx, http.MethodPatch, path, body)
	return err
}

// AggregationPropertiesFixtureReady polls the blueprint until it holds the relation `parent` and the
// properties `size` and `name`, or the timeout ends (a write can be readable later than it is
// acknowledged).
func (c *Client) AggregationPropertiesFixtureReady(ctx context.Context, blueprint string, timeout time.Duration) error {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(blueprint))
	deadline := time.Now().Add(timeout)
	for {
		raw, err := c.aggregationPropertiesRequest(ctx, http.MethodGet, path, nil)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && aggregationPropertiesFixtureHasShape(raw) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("blueprint %q did not show its relation and properties within %s", blueprint, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func aggregationPropertiesFixtureHasShape(raw []byte) bool {
	var envelope struct {
		Blueprint struct {
			Schema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schema"`
			Relations map[string]json.RawMessage `json:"relations"`
		} `json:"blueprint"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return false
	}
	_, hasParent := envelope.Blueprint.Relations["parent"]
	_, hasSize := envelope.Blueprint.Schema.Properties["size"]
	_, hasName := envelope.Blueprint.Schema.Properties["name"]
	return hasParent && hasSize && hasName
}

// AggregationPropertiesFixtureWaitBlueprint polls until the blueprint can be read.
func (c *Client) AggregationPropertiesFixtureWaitBlueprint(ctx context.Context, blueprint string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		_, err := c.GetAggregationProperties(ctx, blueprint)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrNotFound) || time.Now().After(deadline) {
			return fmt.Errorf("waiting for blueprint %q to be readable: %w", blueprint, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}
