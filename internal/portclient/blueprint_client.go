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

// This file is the port_blueprint request path. The shared Client.do retries nothing and
// drops the HTTP status, so the blueprint resource owns its own: 429 retried with backoff on every call (headers
// optional), 5xx retried only for idempotent methods, a create sent once, serverError and X-Trace-Id kept.

const blueprintMaxAttempts = 5

// blueprintBackoffBase is the first retry delay; tests shorten it.
var blueprintBackoffBase = 500 * time.Millisecond

const blueprintBackoffCap = 30 * time.Second

// BlueprintRecord is a Port blueprint as the API returns it. Maps stay raw JSON: the resource owns only some of their keys.
type BlueprintRecord struct {
	Identifier            string          `json:"identifier"`
	Title                 *string         `json:"title"`
	Description           *string         `json:"description"`
	Icon                  *string         `json:"icon"`
	Schema                json.RawMessage `json:"schema"`
	Relations             json.RawMessage `json:"relations"`
	MirrorProperties      json.RawMessage `json:"mirrorProperties"`
	CalculationProperties json.RawMessage `json:"calculationProperties"`
	AggregationProperties json.RawMessage `json:"aggregationProperties"`
	Ownership             json.RawMessage `json:"ownership"`
	ChangelogDestination  json.RawMessage `json:"changelogDestination"`
	IncludeInGlobalSearch *bool           `json:"includeInGlobalSearch"`
	CreatedAt             *string         `json:"createdAt"`
	CreatedBy             *string         `json:"createdBy"`
	UpdatedAt             *string         `json:"updatedAt"`
	UpdatedBy             *string         `json:"updatedBy"`
}

// BlueprintAPIError is a non-success Port response (serverError schema) with the request that caused it.
type BlueprintAPIError struct {
	Method     string
	Path       string
	StatusCode int
	Code       string
	Message    string
	TraceID    string
}

func (e *BlueprintAPIError) Error() string {
	message := e.Message
	if message == "" {
		message = e.Code
	}
	if message == "" {
		message = http.StatusText(e.StatusCode)
	}
	text := fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, message)
	if e.TraceID != "" {
		text += " (trace_id=" + e.TraceID + ")"
	}
	return text
}

// Is lets errors.Is match the package's typed not-found and conflict errors.
func (e *BlueprintAPIError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrConflict:
		return e.StatusCode == http.StatusConflict
	}
	return false
}

// BlueprintCreateOptions are the query parameters of POST /v1/blueprints.
type BlueprintCreateOptions struct {
	// CreateCatalogPage is sent as create_catalog_page only when set.
	CreateCatalogPage *bool
}

func blueprintPath(identifier string) string {
	return "/v1/blueprints/" + url.PathEscape(identifier)
}

type blueprintEnvelope struct {
	OK        bool             `json:"ok"`
	Blueprint *BlueprintRecord `json:"blueprint"`
}

func decodeBlueprintRecord(raw []byte) (*BlueprintRecord, error) {
	var envelope blueprintEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding blueprint response: %w", err)
	}
	if envelope.Blueprint == nil || envelope.Blueprint.Identifier == "" {
		return nil, errors.New("the Port response does not contain exactly one blueprint")
	}
	return envelope.Blueprint, nil
}

// GetBlueprintRecord reads one blueprint. A 404 matches ErrNotFound.
func (c *Client) GetBlueprintRecord(ctx context.Context, identifier string) (*BlueprintRecord, error) {
	raw, err := c.blueprintCall(ctx, http.MethodGet, blueprintPath(identifier), nil, nil)
	if err != nil {
		return nil, err
	}
	return decodeBlueprintRecord(raw)
}

// ListBlueprintRecords reads every blueprint, system blueprints included. The route is not paginated.
func (c *Client) ListBlueprintRecords(ctx context.Context) ([]BlueprintRecord, error) {
	raw, err := c.blueprintCall(ctx, http.MethodGet, "/v1/blueprints", nil, nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Blueprints []BlueprintRecord `json:"blueprints"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding blueprint list: %w", err)
	}
	return envelope.Blueprints, nil
}

// CreateBlueprintRecord sends one POST. The request is never repeated after a 5xx: Port may have written the
// blueprint before failing the response, so the blueprint is read back once and adopted when it matches the request
// ; otherwise the original error is returned.
func (c *Client) CreateBlueprintRecord(ctx context.Context, body map[string]any, opts BlueprintCreateOptions) (*BlueprintRecord, error) {
	query := url.Values{}
	if opts.CreateCatalogPage != nil {
		query.Set("create_catalog_page", strconv.FormatBool(*opts.CreateCatalogPage))
	}
	raw, err := c.blueprintCall(ctx, http.MethodPost, "/v1/blueprints", query, body)
	if err == nil {
		return decodeBlueprintRecord(raw)
	}
	var apiErr *BlueprintAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode < 500 {
		return nil, err
	}
	identifier, _ := body["identifier"].(string)
	title, _ := body["title"].(string)
	adopted, readErr := c.GetBlueprintRecord(ctx, identifier)
	if readErr != nil || adopted.Title == nil || *adopted.Title != title {
		return nil, err
	}
	return adopted, nil
}

// PatchBlueprintRecord sends a sparse PATCH: a deep merge of the keys in the body, null removing a key.
func (c *Client) PatchBlueprintRecord(ctx context.Context, identifier string, body map[string]any) (*BlueprintRecord, error) {
	raw, err := c.blueprintCall(ctx, http.MethodPatch, blueprintPath(identifier), nil, body)
	if err != nil {
		return nil, err
	}
	return decodeBlueprintRecord(raw)
}

// DeleteBlueprintRecord deletes one blueprint, without cascading. A 404 is returned as ErrNotFound for the caller to accept.
func (c *Client) DeleteBlueprintRecord(ctx context.Context, identifier string) error {
	_, err := c.blueprintCall(ctx, http.MethodDelete, blueprintPath(identifier), nil, nil)
	return err
}

// blueprintCall sends a request and returns the body of a 2xx response. 429 is retried for every method with
// backoff; Retry-After and x-ratelimit-reset are honoured when present and never required. 5xx and transport
// errors are retried only for idempotent methods. A 401 re-authenticates once.
func (c *Client) blueprintCall(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}
	idempotent := method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
	reauthenticated := false

	for attempt := 0; ; attempt++ {
		last := attempt+1 >= blueprintMaxAttempts
		status, header, raw, err := c.blueprintSend(ctx, method, path, query, encoded)
		if err != nil {
			if idempotent && !last && ctx.Err() == nil {
				if waitErr := blueprintWait(ctx, blueprintBackoff(attempt)); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, err
		}
		if status >= 200 && status < 300 {
			return raw, nil
		}
		if status == http.StatusUnauthorized && !reauthenticated && c.staticToken == "" {
			reauthenticated = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		if status == http.StatusTooManyRequests && !last {
			delay := blueprintRetryDelay(header, attempt)
			if waitErr := blueprintWait(ctx, delay); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		if idempotent && blueprintServerFailure(status) && !last {
			if waitErr := blueprintWait(ctx, blueprintBackoff(attempt)); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		return nil, blueprintAPIError(method, path, status, header, raw)
	}
}

func (c *Client) blueprintSend(ctx context.Context, method, path string, query url.Values, encoded []byte) (int, http.Header, []byte, error) {
	token, err := c.bearerToken(ctx)
	if err != nil {
		return 0, nil, nil, err
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if encoded != nil {
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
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

func blueprintServerFailure(status int) bool {
	return status == http.StatusInternalServerError || status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func blueprintAPIError(method, path string, status int, header http.Header, raw []byte) *BlueprintAPIError {
	var envelope struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &envelope)
	return &BlueprintAPIError{
		Method:     method,
		Path:       path,
		StatusCode: status,
		Code:       envelope.Error,
		Message:    envelope.Message,
		TraceID:    header.Get("X-Trace-Id"),
	}
}

func blueprintBackoff(attempt int) time.Duration {
	delay := blueprintBackoffBase << attempt
	if delay <= 0 || delay > blueprintBackoffCap {
		return blueprintBackoffCap
	}
	return delay
}

// blueprintRetryDelay reads Retry-After, then x-ratelimit-reset (both in seconds), else backs off exponentially.
func blueprintRetryDelay(header http.Header, attempt int) time.Duration {
	for _, name := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		value := strings.TrimSpace(header.Get(name))
		if value == "" {
			continue
		}
		if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
			delay := time.Duration(seconds * float64(time.Second))
			if delay > blueprintBackoffCap {
				return blueprintBackoffCap
			}
			return delay
		}
	}
	return blueprintBackoff(attempt)
}

func blueprintWait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
