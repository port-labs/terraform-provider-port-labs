// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// blueprintPermissionsMaxRateLimitAttempts bounds the retries of 429 answers.
	blueprintPermissionsMaxRateLimitAttempts = 6
	// blueprintPermissionsMaxLagAttempts bounds the retries of 404 and ok=false right after a blueprint was
	// created: its permissions can lag behind the blueprint. Writes and the
	// post-write read only; a plain Read never retries a 404.
	blueprintPermissionsMaxLagAttempts = 6
	// blueprintPermissionsMaxTransientAttempts bounds retries of transport errors and 5xx for GET and PATCH.
	blueprintPermissionsMaxTransientAttempts = 3
	blueprintPermissionsBaseBackoff          = 500 * time.Millisecond
	blueprintPermissionsMaxBackoff           = 10 * time.Second
	blueprintPermissionsLagBackoff           = 250 * time.Millisecond
)

func blueprintPermissionsPath(blueprintIdentifier string) string {
	return fmt.Sprintf("/v1/blueprints/%s/permissions", url.PathEscape(blueprintIdentifier))
}

// GetBlueprintPermissions reads the permissions of a blueprint. It returns ErrNotFound on HTTP 404.
func (c *Client) GetBlueprintPermissions(ctx context.Context, blueprintIdentifier string) (*BlueprintPermissionsDocument, error) {
	envelope, err := c.blueprintPermissionsRequest(ctx, http.MethodGet, blueprintPermissionsPath(blueprintIdentifier), nil, false)
	if err != nil {
		return nil, err
	}
	return &envelope.Permissions, nil
}

// GetBlueprintPermissionsAfterWrite reads the permissions straight after a write, tolerating the short lag
// during which a just-created blueprint's permissions answer 404.
func (c *Client) GetBlueprintPermissionsAfterWrite(ctx context.Context, blueprintIdentifier string) (*BlueprintPermissionsDocument, error) {
	envelope, err := c.blueprintPermissionsRequest(ctx, http.MethodGet, blueprintPermissionsPath(blueprintIdentifier), nil, true)
	if err != nil {
		return nil, err
	}
	return &envelope.Permissions, nil
}

// PatchBlueprintPermissions sends one PATCH of the managed `entities` children. It never upserts and never
// issues a GET first. Empty lists and maps are sent as [] and {}.
func (c *Client) PatchBlueprintPermissions(ctx context.Context, blueprintIdentifier string, document *BlueprintPermissionsDocument) error {
	normalized := normalizeBlueprintPermissionsDocument(document)
	body, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("encoding blueprint permissions: %w", err)
	}
	_, err = c.blueprintPermissionsRequest(ctx, http.MethodPatch, blueprintPermissionsPath(blueprintIdentifier), body, true)
	return err
}

func normalizeBlueprintPermissionsDocument(document *BlueprintPermissionsDocument) *BlueprintPermissionsDocument {
	out := &BlueprintPermissionsDocument{}
	if document != nil {
		*out = *document
	}
	entities := &out.Entities
	entities.Read = normalizeBlueprintPermissionsAssignee(entities.Read)
	entities.Register = normalizeBlueprintPermissionsAssignee(entities.Register)
	entities.Unregister = normalizeBlueprintPermissionsAssignee(entities.Unregister)
	entities.Update = normalizeBlueprintPermissionsAssignee(entities.Update)
	entities.UpdateProperties = normalizeBlueprintPermissionsAssigneeMap(entities.UpdateProperties)
	entities.UpdateRelations = normalizeBlueprintPermissionsAssigneeMap(entities.UpdateRelations)
	return out
}

func normalizeBlueprintPermissionsAssignee(in *BlueprintPermissionsAssignee) *BlueprintPermissionsAssignee {
	if in == nil {
		return nil
	}
	out := *in
	if out.Users == nil {
		out.Users = []string{}
	}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	if out.Teams == nil {
		out.Teams = []string{}
	}
	return &out
}

func normalizeBlueprintPermissionsAssigneeMap(in map[string]BlueprintPermissionsAssignee) map[string]BlueprintPermissionsAssignee {
	out := make(map[string]BlueprintPermissionsAssignee, len(in))
	for key, value := range in {
		assignee := value
		out[key] = *normalizeBlueprintPermissionsAssignee(&assignee)
	}
	return out
}

type blueprintPermissionsAnswer struct {
	status int
	header http.Header
	raw    []byte
}

// blueprintPermissionsRequest runs one logical request against the permissions endpoint. The shared client's
// do neither retries 429 nor exposes the status code, so this loop owns both. It never sends a POST.
func (c *Client) blueprintPermissionsRequest(
	ctx context.Context,
	method, path string,
	body []byte,
	retryLag bool,
) (*blueprintPermissionsEnvelope, error) {
	idempotent := method == http.MethodGet || method == http.MethodPatch
	var rateLimited, lagged, transient int
	refreshedToken := false

	for {
		answer, err := c.blueprintPermissionsRoundTrip(ctx, method, path, body)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			transient++
			if !idempotent || transient >= blueprintPermissionsMaxTransientAttempts {
				return nil, err
			}
			if sleepErr := blueprintPermissionsSleep(ctx, blueprintPermissionsBackoff(transient)); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}

		switch {
		case answer.status >= 200 && answer.status < 300:
			envelope, decodeErr := decodeBlueprintPermissionsEnvelope(answer)
			if decodeErr == nil {
				return envelope, nil
			}
			if !retryLag || lagged+1 >= blueprintPermissionsMaxLagAttempts {
				return nil, decodeErr
			}
			lagged++
			if sleepErr := blueprintPermissionsSleep(ctx, time.Duration(lagged)*blueprintPermissionsLagBackoff); sleepErr != nil {
				return nil, sleepErr
			}
			continue

		case answer.status == http.StatusTooManyRequests:
			rateLimited++
			if rateLimited >= blueprintPermissionsMaxRateLimitAttempts {
				return nil, newBlueprintPermissionsError(answer)
			}
			wait, ok := blueprintPermissionsRetryAfter(answer.header)
			if !ok {
				wait = blueprintPermissionsBackoff(rateLimited)
			}
			if sleepErr := blueprintPermissionsSleep(ctx, wait); sleepErr != nil {
				return nil, sleepErr
			}
			continue

		case answer.status == http.StatusUnauthorized && c.staticToken == "" && !refreshedToken:
			refreshedToken = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue

		case answer.status == http.StatusNotFound && retryLag && lagged+1 < blueprintPermissionsMaxLagAttempts:
			lagged++
			if sleepErr := blueprintPermissionsSleep(ctx, time.Duration(lagged)*blueprintPermissionsLagBackoff); sleepErr != nil {
				return nil, sleepErr
			}
			continue

		case idempotent && isBlueprintPermissionsTransientStatus(answer.status) && transient+1 < blueprintPermissionsMaxTransientAttempts:
			transient++
			if sleepErr := blueprintPermissionsSleep(ctx, blueprintPermissionsBackoff(transient)); sleepErr != nil {
				return nil, sleepErr
			}
			continue

		default:
			return nil, newBlueprintPermissionsError(answer)
		}
	}
}

func isBlueprintPermissionsTransientStatus(status int) bool {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func (c *Client) blueprintPermissionsRoundTrip(ctx context.Context, method, path string, body []byte) (*blueprintPermissionsAnswer, error) {
	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling Port API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading Port API response: %w", err)
	}
	return &blueprintPermissionsAnswer{status: resp.StatusCode, header: resp.Header, raw: raw}, nil
}

// decodeBlueprintPermissionsEnvelope decodes a 2xx answer defensively: the spec declares no success response
// for either operation, so only an explicit ok=false is an error.
func decodeBlueprintPermissionsEnvelope(answer *blueprintPermissionsAnswer) (*blueprintPermissionsEnvelope, error) {
	var envelope blueprintPermissionsEnvelope
	if len(bytes.TrimSpace(answer.raw)) > 0 {
		if err := json.Unmarshal(answer.raw, &envelope); err != nil {
			return nil, fmt.Errorf("decoding blueprint permissions response: %w", err)
		}
	}
	if envelope.OK != nil && !*envelope.OK {
		return nil, &BlueprintPermissionsError{
			StatusCode: answer.status,
			Code:       envelope.Error,
			Message:    envelope.Message,
			TraceID:    answer.header.Get("X-Trace-Id"),
		}
	}
	return &envelope, nil
}

func newBlueprintPermissionsError(answer *blueprintPermissionsAnswer) error {
	apiErr := &BlueprintPermissionsError{StatusCode: answer.status, TraceID: answer.header.Get("X-Trace-Id")}
	var envelope blueprintPermissionsEnvelope
	if err := json.Unmarshal(answer.raw, &envelope); err == nil {
		apiErr.Code = envelope.Error
		apiErr.Message = envelope.Message
	}
	return apiErr
}

func blueprintPermissionsBackoff(attempt int) time.Duration {
	backoff := blueprintPermissionsBaseBackoff
	for i := 1; i < attempt && backoff < blueprintPermissionsMaxBackoff; i++ {
		backoff *= 2
	}
	return min(backoff, blueprintPermissionsMaxBackoff)
}

// blueprintPermissionsRetryAfter reads Retry-After or x-ratelimit-reset (seconds). Neither is required.
func blueprintPermissionsRetryAfter(header http.Header) (time.Duration, bool) {
	for _, name := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		value := strings.TrimSpace(header.Get(name))
		if value == "" {
			continue
		}
		seconds, err := strconv.ParseFloat(value, 64)
		if err != nil || seconds < 0 {
			continue
		}
		return min(time.Duration(seconds*float64(time.Second)), 30*time.Second), true
	}
	return 0, false
}

func blueprintPermissionsSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
