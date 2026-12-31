// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Blueprint relation routes retry 429 for every method and 5xx for GET only. The retry lives here, not in
// the shared client, so port_blueprint_relation changes no shared file. A write is
// never sent again after a 5xx: the relation is read back by the caller instead.
const blueprintRelationMaxAttempts = 5

var (
	blueprintRelationRetryBase = 500 * time.Millisecond
	blueprintRelationRetryMax  = 30 * time.Second
)

// BlueprintRelationAPIError is a non-2xx response from a blueprint route. It keeps the HTTP status so the
// resource can map input errors (400, 404, 422) to an attribute and everything else to the resource.
type BlueprintRelationAPIError struct {
	StatusCode int
	Message    string
	TraceID    string
}

// Unwrap makes a 404 match ErrNotFound.
func (e *BlueprintRelationAPIError) Unwrap() error {
	if e.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	return nil
}

func (e *BlueprintRelationAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = fmt.Sprintf("Port API returned HTTP %d", e.StatusCode)
	}
	if e.TraceID != "" {
		return fmt.Sprintf("%s (trace_id=%s)", msg, e.TraceID)
	}
	return msg
}

// BlueprintRelationNotFoundError says which part of a relation lookup is missing: the blueprint, or only
// the relation key inside an existing blueprint. It matches ErrNotFound.
type BlueprintRelationNotFoundError struct {
	Blueprint        string
	Identifier       string
	BlueprintMissing bool
}

// Unwrap makes the error match ErrNotFound.
func (e *BlueprintRelationNotFoundError) Unwrap() error { return ErrNotFound }

func (e *BlueprintRelationNotFoundError) Error() string {
	if e.BlueprintMissing {
		return fmt.Sprintf("blueprint %q does not exist", e.Blueprint)
	}
	return fmt.Sprintf("blueprint %q has no relation %q", e.Blueprint, e.Identifier)
}

// BlueprintRelation is one entry of a blueprint's relations map. The relation fields `type` and `union`
// are not modelled and are ignored on decode.
type BlueprintRelation struct {
	Target      string  `json:"target"`
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Many        bool    `json:"many"`
	Required    bool    `json:"required"`
}

// BlueprintRelationInput is the whole relation object this resource writes. Port requires target, many and
// required in the relation object, so they are always sent; title and description only when set.
type BlueprintRelationInput struct {
	Target      string
	Many        bool
	Required    bool
	Title       *string
	Description *string
}

func (in BlueprintRelationInput) object() map[string]any {
	object := map[string]any{
		"target":   in.Target,
		"many":     in.Many,
		"required": in.Required,
	}
	if in.Title != nil {
		object["title"] = *in.Title
	}
	if in.Description != nil {
		object["description"] = *in.Description
	}
	return object
}

// BlueprintRelationPatchBody is the body of a PATCH that sets one relation key. A nil input removes the key.
func BlueprintRelationPatchBody(identifier string, in *BlueprintRelationInput) map[string]any {
	var value any
	if in != nil {
		value = in.object()
	}
	return map[string]any{"relations": map[string]any{identifier: value}}
}

// GetBlueprintRelation reads one relation of a blueprint. A missing blueprint or a missing relation key
// returns a *BlueprintRelationNotFoundError.
func (c *Client) GetBlueprintRelation(ctx context.Context, blueprint, identifier string) (*BlueprintRelation, error) {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(blueprint))
	raw, err := c.blueprintRelationRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, &BlueprintRelationNotFoundError{Blueprint: blueprint, Identifier: identifier, BlueprintMissing: true}
		}
		return nil, err
	}
	return decodeBlueprintRelation(raw, blueprint, identifier)
}

// SetBlueprintRelation writes the one relation key with a PATCH and returns the relation Port stored.
// Create and Update both use it; the PATCH never names another key. When the
// response does not carry the key, the blueprint is read once.
func (c *Client) SetBlueprintRelation(ctx context.Context, blueprint, identifier string, in BlueprintRelationInput) (*BlueprintRelation, error) {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(blueprint))
	body := BlueprintRelationPatchBody(identifier, &in)
	raw, err := c.blueprintRelationRequest(ctx, http.MethodPatch, path, body)
	if err != nil {
		return nil, err
	}
	relation, decodeErr := decodeBlueprintRelation(raw, blueprint, identifier)
	if decodeErr == nil {
		return relation, nil
	}
	return c.GetBlueprintRelation(ctx, blueprint, identifier)
}

// RemoveBlueprintRelation deletes the one relation key with `{relations: {key: null}}`. The blueprint is
// never deleted. A missing blueprint or key is success; a 400 or 422 is success when a read shows the key
// is gone, and the original error otherwise.
func (c *Client) RemoveBlueprintRelation(ctx context.Context, blueprint, identifier string) error {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(blueprint))
	body := BlueprintRelationPatchBody(identifier, nil)
	_, err := c.blueprintRelationRequest(ctx, http.MethodPatch, path, body)
	if err == nil {
		return nil
	}
	var apiErr *BlueprintRelationAPIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.StatusCode {
	case http.StatusNotFound:
		return nil
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		if _, getErr := c.GetBlueprintRelation(ctx, blueprint, identifier); errors.Is(getErr, ErrNotFound) {
			return nil
		}
	}
	return err
}

func decodeBlueprintRelation(raw []byte, blueprint, identifier string) (*BlueprintRelation, error) {
	var envelope struct {
		OK        bool `json:"ok"`
		Blueprint *struct {
			Relations map[string]json.RawMessage `json:"relations"`
		} `json:"blueprint"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding blueprint response: %w", err)
	}
	if !envelope.OK || envelope.Blueprint == nil {
		return nil, errors.New("blueprint response has no blueprint")
	}
	value, ok := envelope.Blueprint.Relations[identifier]
	if !ok || strings.TrimSpace(string(value)) == "null" {
		return nil, &BlueprintRelationNotFoundError{Blueprint: blueprint, Identifier: identifier}
	}
	var relation BlueprintRelation
	if err := json.Unmarshal(value, &relation); err != nil {
		return nil, fmt.Errorf("decoding relation %q: %w", identifier, err)
	}
	return &relation, nil
}

func (c *Client) blueprintRelationRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}
	idempotent := method == http.MethodGet
	reauthenticated := false
	for attempt := 1; ; attempt++ {
		status, header, raw, err := c.blueprintRelationRoundTrip(ctx, method, path, encoded)
		if err != nil {
			if !idempotent || attempt >= blueprintRelationMaxAttempts {
				return nil, err
			}
			if waitErr := blueprintRelationWait(ctx, blueprintRelationRetryDelay(attempt, nil)); waitErr != nil {
				return nil, waitErr
			}
			continue
		}

		switch {
		case status >= 200 && status < 300:
			return raw, nil
		case status == http.StatusUnauthorized && c.staticToken == "" && !reauthenticated:
			reauthenticated = true
			c.resetBlueprintRelationAccessToken()
			continue
		case status == http.StatusTooManyRequests && attempt < blueprintRelationMaxAttempts:
			if waitErr := blueprintRelationWait(ctx, blueprintRelationRetryDelay(attempt, header)); waitErr != nil {
				return nil, waitErr
			}
			continue
		case idempotent && attempt < blueprintRelationMaxAttempts && (status == http.StatusInternalServerError ||
			status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout):
			if waitErr := blueprintRelationWait(ctx, blueprintRelationRetryDelay(attempt, nil)); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		return nil, blueprintRelationAPIErrorFrom(status, header, raw)
	}
}

func (c *Client) blueprintRelationRoundTrip(ctx context.Context, method, path string, body []byte) (int, http.Header, []byte, error) {
	token, err := c.bearerToken(ctx)
	if err != nil {
		return 0, nil, nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("calling Port API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("reading Port API response: %w", err)
	}
	return resp.StatusCode, resp.Header, raw, nil
}

func (c *Client) resetBlueprintRelationAccessToken() {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	c.accessToken = ""
	c.tokenExpiry = time.Time{}
}

func blueprintRelationAPIErrorFrom(status int, header http.Header, raw []byte) error {
	var envelope struct {
		Message   string `json:"message"`
		ErrorCode string `json:"error"`
	}
	_ = json.Unmarshal(raw, &envelope)
	message := envelope.Message
	if message == "" {
		message = envelope.ErrorCode
	}
	return &BlueprintRelationAPIError{StatusCode: status, Message: message, TraceID: header.Get("X-Trace-Id")}
}

// blueprintRelationRetryDelay honours Retry-After and x-ratelimit-reset (seconds) when present and falls
// back to exponential backoff. The headers are optional: some routes send none.
func blueprintRelationRetryDelay(attempt int, header http.Header) time.Duration {
	for _, name := range []string{"Retry-After", "x-ratelimit-reset"} {
		seconds, err := strconv.Atoi(strings.TrimSpace(header.Get(name)))
		if err == nil && seconds >= 0 {
			return min(time.Duration(seconds)*time.Second, blueprintRelationRetryMax)
		}
	}
	return min(blueprintRelationRetryBase<<(attempt-1), blueprintRelationRetryMax)
}

func blueprintRelationWait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
