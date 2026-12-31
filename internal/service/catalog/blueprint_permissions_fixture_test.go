// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// blueprintPermissionsFixture names the objects the acceptance tests of port_blueprint_permissions need: a
// blueprint with one property and one relation, and the blueprint that relation targets. They are created
// through the Port API client, never through another resource.
type blueprintPermissionsFixture struct {
	BlueprintIdentifier string
	TargetIdentifier    string
	PropertyKey         string
	RelationKey         string
}

const blueprintPermissionsFixtureReadyTries = 10

// newBlueprintPermissionsFixture names the fixture objects without creating them, so a test can register their
// cleanup before the first request.
func newBlueprintPermissionsFixture(identifier string) *blueprintPermissionsFixture {
	return &blueprintPermissionsFixture{
		BlueprintIdentifier: identifier,
		TargetIdentifier:    identifier + "-target",
		PropertyKey:         "example_property",
		RelationKey:         "example_relation",
	}
}

// testAccCreateBlueprintPermissionsFixture creates the target blueprint and the fixture blueprint, and waits
// until both can be read.
func testAccCreateBlueprintPermissionsFixture(ctx context.Context, c *portclient.Client, fixture *blueprintPermissionsFixture) error {
	target := map[string]any{
		"identifier": fixture.TargetIdentifier,
		"title":      "TF acc permissions target",
		"schema":     map[string]any{"properties": map[string]any{}},
	}
	if _, err := c.Do(ctx, http.MethodPost, "/v1/blueprints", target); err != nil {
		return fmt.Errorf("creating target blueprint %q: %w", fixture.TargetIdentifier, err)
	}
	if err := testAccWaitBlueprintPermissionsFixtureReadable(ctx, c, fixture.TargetIdentifier); err != nil {
		return err
	}

	main := map[string]any{
		"identifier": fixture.BlueprintIdentifier,
		"title":      "TF acc permissions",
		"schema": map[string]any{
			"properties": map[string]any{
				fixture.PropertyKey: map[string]any{"type": "string", "title": "Example property"},
			},
		},
		"relations": map[string]any{
			fixture.RelationKey: map[string]any{
				"title":    "Example relation",
				"target":   fixture.TargetIdentifier,
				"required": false,
				"many":     false,
			},
		},
	}
	if _, err := c.Do(ctx, http.MethodPost, "/v1/blueprints", main); err != nil {
		return fmt.Errorf("creating blueprint %q: %w", fixture.BlueprintIdentifier, err)
	}
	return testAccWaitBlueprintPermissionsFixtureReadable(ctx, c, fixture.BlueprintIdentifier)
}

func testAccWaitBlueprintPermissionsFixtureReadable(ctx context.Context, c *portclient.Client, identifier string) error {
	path := "/v1/blueprints/" + url.PathEscape(identifier)
	var lastErr error
	for attempt := 1; attempt <= blueprintPermissionsFixtureReadyTries; attempt++ {
		_, lastErr = c.Do(ctx, http.MethodGet, path, nil)
		if lastErr == nil {
			return nil
		}
		if !errors.Is(lastErr, portclient.ErrNotFound) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
		}
	}
	return fmt.Errorf("blueprint %q not readable after create: %w", identifier, lastErr)
}

// testAccDeleteBlueprintPermissionsFixture removes the fixture blueprint, then its relation target. Not-found is success.
func testAccDeleteBlueprintPermissionsFixture(ctx context.Context, c *portclient.Client, fixture *blueprintPermissionsFixture) error {
	if fixture == nil {
		return nil
	}
	var errs []error
	for _, identifier := range []string{fixture.BlueprintIdentifier, fixture.TargetIdentifier} {
		if identifier == "" {
			continue
		}
		_, err := c.Do(ctx, http.MethodDelete, "/v1/blueprints/"+url.PathEscape(identifier), nil)
		if err != nil && !errors.Is(err, portclient.ErrNotFound) {
			errs = append(errs, fmt.Errorf("deleting blueprint %q: %w", identifier, err))
		}
	}
	return errors.Join(errs...)
}

// testAccSeedBlueprintPermissionsReadProperties writes one readProperties entry as another writer (the Port
// UI) would, so a test can prove the resource leaves it alone. The permissions of a just-created blueprint
// can lag, so a 404 is retried briefly.
func testAccSeedBlueprintPermissionsReadProperties(ctx context.Context, c *portclient.Client, fixture *blueprintPermissionsFixture) error {
	path := fmt.Sprintf("/v1/blueprints/%s/permissions", url.PathEscape(fixture.BlueprintIdentifier))
	body := map[string]any{"entities": map[string]any{"readProperties": map[string]any{
		fixture.PropertyKey: map[string]any{"users": []string{}, "teams": []string{}, "roles": []string{"Admin"}},
	}}}
	var lastErr error
	for attempt := 1; attempt <= blueprintPermissionsFixtureReadyTries; attempt++ {
		if _, lastErr = c.Do(ctx, http.MethodPatch, path, body); lastErr == nil {
			return nil
		}
		if !errors.Is(lastErr, portclient.ErrNotFound) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
		}
	}
	return lastErr
}
