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

// CreateSelfServiceAction provisions a minimal self-service action for acceptance tests.
func (c *Client) CreateSelfServiceAction(ctx context.Context, identifier, title, blueprintIdentifier string) error {
	body := map[string]any{
		"identifier": identifier,
		"title":      title,
		"icon":       "Default",
		"trigger": map[string]any{
			"type":                "self-service",
			"operation":           "CREATE",
			"blueprintIdentifier": blueprintIdentifier,
			"userInputs": map[string]any{
				"properties": map[string]any{},
				"required":   []string{},
				"order":      []string{},
			},
		},
		"invocationMethod": map[string]any{
			"type": "WEBHOOK",
			"url":  "https://example.com/tf-acc-webhook",
		},
	}
	_, err := c.do(ctx, http.MethodPost, "/v1/actions", body)
	if err != nil {
		return fmt.Errorf("creating action %s: %w", identifier, err)
	}
	return nil
}

// ActionExists reports whether an action is present.
func (c *Client) ActionExists(ctx context.Context, identifier string) (bool, error) {
	path := "/v1/actions/" + url.PathEscape(identifier)
	raw, err := c.do(ctx, http.MethodGet, path, nil)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var envelope struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return false, err
	}
	return envelope.OK, nil
}
