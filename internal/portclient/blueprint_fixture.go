// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// CreateBlueprint provisions a minimal blueprint for acceptance-test fixtures.
func (c *Client) CreateBlueprint(ctx context.Context, identifier, title string) error {
	body := map[string]any{
		"identifier": identifier,
		"title":      title,
		"schema": map[string]any{
			"properties": map[string]any{},
		},
	}
	raw, err := c.do(ctx, http.MethodPost, "/v1/blueprints", body)
	if err != nil {
		return err
	}
	var envelope struct {
		OK bool `json:"ok"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return fmt.Errorf("decoding blueprint create response: %w", err)
		}
		if !envelope.OK {
			return fmt.Errorf("blueprint create returned ok=false")
		}
	}
	return nil
}

// DeleteBlueprint removes a blueprint created for tests. Not-found is success.
func (c *Client) DeleteBlueprint(ctx context.Context, identifier string) error {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(identifier))
	_, err := c.do(ctx, http.MethodDelete, path, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
