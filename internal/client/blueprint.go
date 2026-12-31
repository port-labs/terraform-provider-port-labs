// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Blueprint is the Port blueprint document at the wire boundary.
type Blueprint struct {
	Identifier            string          `json:"identifier"`
	Title                 string          `json:"title"`
	Description           *string         `json:"description,omitempty"`
	Icon                  *string         `json:"icon,omitempty"`
	Schema                json.RawMessage `json:"schema"`
	Relations             json.RawMessage `json:"relations,omitempty"`
	MirrorProperties      json.RawMessage `json:"mirrorProperties,omitempty"`
	CalculationProperties json.RawMessage `json:"calculationProperties,omitempty"`
	AggregationProperties json.RawMessage `json:"aggregationProperties,omitempty"`
	Ownership             json.RawMessage `json:"ownership,omitempty"`
	ChangelogDestination  json.RawMessage `json:"changelogDestination,omitempty"`
	IncludeInGlobalSearch *bool           `json:"includeInGlobalSearch,omitempty"`
	CreatedAt             string          `json:"createdAt,omitempty"`
	CreatedBy             string          `json:"createdBy,omitempty"`
	UpdatedAt             string          `json:"updatedAt,omitempty"`
	UpdatedBy             string          `json:"updatedBy,omitempty"`
}

type blueprintEnvelope struct {
	OK        bool      `json:"ok"`
	Blueprint Blueprint `json:"blueprint"`
}

// CreateBlueprint POST /v1/blueprints.
func (c *Client) CreateBlueprint(ctx context.Context, bp Blueprint) (*Blueprint, error) {
	body, err := json.Marshal(bp)
	if err != nil {
		return nil, fmt.Errorf("marshal blueprint: %w", err)
	}

	respBody, _, err := c.do(ctx, http.MethodPost, "/v1/blueprints", nil, body)
	if err != nil {
		return nil, err
	}

	return decodeBlueprint(respBody)
}

// GetBlueprint GET /v1/blueprints/{identifier}.
func (c *Client) GetBlueprint(ctx context.Context, identifier string) (*Blueprint, error) {
	path := fmt.Sprintf("/v1/blueprints/%s", EncodeIdentifier(identifier))
	respBody, _, err := c.do(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}

	return decodeBlueprint(respBody)
}

// DeleteBlueprint DELETE /v1/blueprints/{identifier}.
func (c *Client) DeleteBlueprint(ctx context.Context, identifier string, deleteActions bool) error {
	path := fmt.Sprintf("/v1/blueprints/%s", EncodeIdentifier(identifier))
	query := url.Values{}
	if deleteActions {
		query.Set("delete_actions", "true")
	}

	_, _, err := c.do(ctx, http.MethodDelete, path, query, nil)
	return err
}

func decodeBlueprint(body []byte) (*Blueprint, error) {
	var env blueprintEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode blueprint response: %w", err)
	}
	return &env.Blueprint, nil
}
