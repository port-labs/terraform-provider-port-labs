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

const blueprintExtensionMaxAttempts = 6

var (
	blueprintExtensionBackoffBase = 500 * time.Millisecond
	blueprintExtensionBackoffCap  = 30 * time.Second
)

// BlueprintExtensionAPIError is a non-2xx answer of the blueprint endpoints. A 404 satisfies errors.Is(err, ErrNotFound).
type BlueprintExtensionAPIError struct {
	Status  int
	Code    string
	Message string
	TraceID string
}

func (e *BlueprintExtensionAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = fmt.Sprintf("Port API returned HTTP %d", e.Status)
	}
	if e.TraceID != "" {
		return fmt.Sprintf("%s (HTTP %d, trace_id=%s)", msg, e.Status, e.TraceID)
	}
	return fmt.Sprintf("%s (HTTP %d)", msg, e.Status)
}

// Is reports a 404 as ErrNotFound so callers classify by type, never by text.
func (e *BlueprintExtensionAPIError) Is(target error) bool {
	return target == ErrNotFound && e.Status == http.StatusNotFound
}

// BlueprintExtensionBlueprint holds the blueprint keys the extension resource reads. Entries are decoded JSON
// objects; numbers keep their literal form (json.Number).
type BlueprintExtensionBlueprint struct {
	Identifier            string
	Properties            map[string]any
	Required              []string
	Relations             map[string]any
	MirrorProperties      map[string]any
	CalculationProperties map[string]any
	IncludeInGlobalSearch *bool
}

type blueprintExtensionWire struct {
	Identifier string `json:"identifier"`
	Schema     struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	} `json:"schema"`
	Relations             json.RawMessage `json:"relations"`
	MirrorProperties      json.RawMessage `json:"mirrorProperties"`
	CalculationProperties json.RawMessage `json:"calculationProperties"`
	IncludeInGlobalSearch *bool           `json:"includeInGlobalSearch"`
}

func decodeBlueprintExtensionMap(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	out := map[string]any{}
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// DecodeBlueprintExtensionBlueprint decodes a `{"ok": true, "blueprint": {...}}` envelope.
func DecodeBlueprintExtensionBlueprint(raw []byte) (*BlueprintExtensionBlueprint, error) {
	var envelope struct {
		Blueprint blueprintExtensionWire `json:"blueprint"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding blueprint response: %w", err)
	}
	w := envelope.Blueprint
	out := &BlueprintExtensionBlueprint{
		Identifier:            w.Identifier,
		Required:              w.Schema.Required,
		IncludeInGlobalSearch: w.IncludeInGlobalSearch,
	}
	var err error
	if out.Properties, err = decodeBlueprintExtensionMap(w.Schema.Properties); err != nil {
		return nil, fmt.Errorf("decoding blueprint schema.properties: %w", err)
	}
	if out.Relations, err = decodeBlueprintExtensionMap(w.Relations); err != nil {
		return nil, fmt.Errorf("decoding blueprint relations: %w", err)
	}
	if out.MirrorProperties, err = decodeBlueprintExtensionMap(w.MirrorProperties); err != nil {
		return nil, fmt.Errorf("decoding blueprint mirrorProperties: %w", err)
	}
	if out.CalculationProperties, err = decodeBlueprintExtensionMap(w.CalculationProperties); err != nil {
		return nil, fmt.Errorf("decoding blueprint calculationProperties: %w", err)
	}
	return out, nil
}

func blueprintExtensionPath(identifier string) string {
	return "/v1/blueprints/" + url.PathEscape(identifier)
}

// GetBlueprintExtensionBlueprint reads a blueprint. A missing blueprint satisfies errors.Is(err, ErrNotFound).
func (c *Client) GetBlueprintExtensionBlueprint(ctx context.Context, identifier string) (*BlueprintExtensionBlueprint, error) {
	raw, err := c.doBlueprintExtension(ctx, http.MethodGet, blueprintExtensionPath(identifier), nil)
	if err != nil {
		return nil, err
	}
	return DecodeBlueprintExtensionBlueprint(raw)
}

// GetBlueprintExtensionStructure reads the Port-managed base of a system blueprint. Any other blueprint answers 404
// (errors.Is(err, ErrNotFound)): it has no protected keys.
func (c *Client) GetBlueprintExtensionStructure(ctx context.Context, identifier string) (*BlueprintExtensionBlueprint, error) {
	path := "/v1/blueprints/system/" + url.PathEscape(identifier) + "/structure"
	raw, err := c.doBlueprintExtension(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return DecodeBlueprintExtensionBlueprint(raw)
}

// PatchBlueprintExtensionBlueprint sends one sparse PATCH of the owned keys and returns the blueprint Port answers with.
func (c *Client) PatchBlueprintExtensionBlueprint(ctx context.Context, identifier string, body map[string]any) (*BlueprintExtensionBlueprint, error) {
	raw, err := c.doBlueprintExtension(ctx, http.MethodPatch, blueprintExtensionPath(identifier), body)
	if err != nil {
		return nil, err
	}
	return DecodeBlueprintExtensionBlueprint(raw)
}

func blueprintExtensionIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func blueprintExtensionBackoff(attempt int) time.Duration {
	d := blueprintExtensionBackoffBase << (attempt - 1)
	if d <= 0 || d > blueprintExtensionBackoffCap {
		return blueprintExtensionBackoffCap
	}
	return d
}

// blueprintExtensionRetryDelay honours Retry-After and x-ratelimit-reset (seconds) when present and falls back to
// exponential backoff: Port sends no rate-limit headers on some routes.
func blueprintExtensionRetryDelay(h http.Header, attempt int) time.Duration {
	for _, name := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		v := strings.TrimSpace(h.Get(name))
		if v == "" {
			continue
		}
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
			d := time.Duration(secs * float64(time.Second))
			if d > blueprintExtensionBackoffCap {
				d = blueprintExtensionBackoffCap
			}
			return d
		}
	}
	return blueprintExtensionBackoff(attempt)
}

func blueprintExtensionSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// doBlueprintExtension is this resource's own transport: it retries 429 on every call (with or without rate-limit
// headers), 5xx and transport errors for idempotent methods only, and re-authenticates once on 401.
func (c *Client) doBlueprintExtension(ctx context.Context, method, path string, body any) ([]byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}

	refreshed := false
	for attempt := 1; ; attempt++ {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if encoded != nil {
			reader = bytes.NewReader(encoded)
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
			if blueprintExtensionIdempotent(method) && attempt < blueprintExtensionMaxAttempts && ctx.Err() == nil {
				if sleepErr := blueprintExtensionSleep(ctx, blueprintExtensionBackoff(attempt)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("reading Port API response: %w", readErr)
		}
		status := resp.StatusCode

		if status == http.StatusTooManyRequests && attempt < blueprintExtensionMaxAttempts {
			if sleepErr := blueprintExtensionSleep(ctx, blueprintExtensionRetryDelay(resp.Header, attempt)); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		if status == http.StatusUnauthorized && !refreshed && c.staticToken == "" {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		if status >= 500 && blueprintExtensionIdempotent(method) && attempt < blueprintExtensionMaxAttempts {
			if sleepErr := blueprintExtensionSleep(ctx, blueprintExtensionBackoff(attempt)); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		if status >= 200 && status < 300 {
			return raw, nil
		}

		apiErr := &BlueprintExtensionAPIError{Status: status, TraceID: resp.Header.Get("X-Trace-Id")}
		var se struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &se) == nil {
			apiErr.Code, apiErr.Message = se.Error, se.Message
		}
		return nil, apiErr
	}
}
