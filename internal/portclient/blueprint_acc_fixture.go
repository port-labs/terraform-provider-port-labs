// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// The helpers in this file set up and tear down blueprints for the port_blueprint acceptance tests with the
// resource's own client, never through another resource. Port is eventually consistent,
// so every helper that creates waits until the blueprint can be read.

const blueprintFixtureReadTimeout = 60 * time.Second

// PostBlueprintFixture creates a blueprint from a raw body and waits until Port can read it back.
func (c *Client) PostBlueprintFixture(ctx context.Context, body map[string]any) error {
	raw, err := c.blueprintCall(ctx, http.MethodPost, "/v1/blueprints", nil, body)
	if err != nil {
		return err
	}
	if _, err := decodeBlueprintRecord(raw); err != nil {
		return err
	}
	identifier, _ := body["identifier"].(string)
	return c.AwaitBlueprintReadable(ctx, identifier)
}

// PatchBlueprintFixture changes a blueprint the way another writer (an integration, the UI, another resource) would.
func (c *Client) PatchBlueprintFixture(ctx context.Context, identifier string, body map[string]any) error {
	_, err := c.PatchBlueprintRecord(ctx, identifier, body)
	return err
}

// RemoveBlueprintFixture deletes a fixture blueprint. A blueprint that is already gone is success.
func (c *Client) RemoveBlueprintFixture(ctx context.Context, identifier string) error {
	err := c.DeleteBlueprintRecord(ctx, identifier)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("removing fixture blueprint %q: %w", identifier, err)
	}
	return nil
}

// AwaitBlueprintReadable polls GET until the blueprint exists, for at most a minute.
func (c *Client) AwaitBlueprintReadable(ctx context.Context, identifier string) error {
	deadline := time.Now().Add(blueprintFixtureReadTimeout)
	for {
		_, err := c.GetBlueprintRecord(ctx, identifier)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrNotFound) || time.Now().After(deadline) {
			return fmt.Errorf("waiting for blueprint %q to be readable: %w", identifier, err)
		}
		if waitErr := blueprintWait(ctx, 500*time.Millisecond); waitErr != nil {
			return waitErr
		}
	}
}
