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

// The aggregation properties routes (GET and PATCH of one blueprint) retry 429 for every method and 5xx for
// GET only. The retry lives here, not in the shared client, so port_aggregation_properties changes no shared
// file. A PATCH is never sent again after a 5xx: the caller reads the blueprint back and
// decides.
const aggregationPropertiesMaxAttempts = 6

var (
	// aggregationPropertiesSecond is the unit of the seconds in Retry-After and x-ratelimit-reset and of the
	// exponential backoff. Tests shorten it.
	aggregationPropertiesSecond = time.Second
	// aggregationPropertiesMaxWait caps one wait, in units of aggregationPropertiesSecond.
	aggregationPropertiesMaxWait = 30
)

// AggregationPropertiesAPIError is a non-2xx response from the blueprint route. It keeps the HTTP status so the
// resource can map input errors (400, 404, 422) to an attribute and everything else to the resource.
type AggregationPropertiesAPIError struct {
	StatusCode int
	Message    string
	TraceID    string
}

// Unwrap makes a 404 match ErrNotFound.
func (e *AggregationPropertiesAPIError) Unwrap() error {
	if e.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	return nil
}

func (e *AggregationPropertiesAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", e.StatusCode)
	}
	if e.TraceID != "" {
		return fmt.Sprintf("%s (trace_id=%s)", msg, e.TraceID)
	}
	return msg
}

// AggregationCalculationSpec is the calculationSpec of one aggregation property. Only the fields of the
// selected method are set; the rest are omitted from the JSON.
type AggregationCalculationSpec struct {
	Func          string `json:"func"`
	CalculationBy string `json:"calculationBy"`
	Property      string `json:"property,omitempty"`
	AverageOf     string `json:"averageOf,omitempty"`
	MeasureTimeBy string `json:"measureTimeBy,omitempty"`
}

// AggregationPathFilter is one entry of pathFilter.
type AggregationPathFilter struct {
	Path          []string `json:"path"`
	FromBlueprint *string  `json:"fromBlueprint,omitempty"`
}

// AggregationProperty is one entry of a blueprint's aggregationProperties map. The response-only field `type`
// is not modelled: it is ignored on decode and never sent.
type AggregationProperty struct {
	Title           string                     `json:"title"`
	Description     *string                    `json:"description,omitempty"`
	Icon            *string                    `json:"icon,omitempty"`
	Target          string                     `json:"target"`
	CalculationSpec AggregationCalculationSpec `json:"calculationSpec"`
	Query           json.RawMessage            `json:"query,omitempty"`
	PathFilter      []AggregationPathFilter    `json:"pathFilter,omitempty"`
}

// AggregationPropertiesPatchBody is the body of a PATCH of aggregation property keys: a nil value removes the
// key. It never carries another top-level field.
func AggregationPropertiesPatchBody(properties map[string]*AggregationProperty) map[string]any {
	return map[string]any{"aggregationProperties": properties}
}

// GetAggregationProperties reads every aggregation property of a blueprint. A missing blueprint returns an
// error matching ErrNotFound; a blueprint without aggregation properties returns an empty map.
func (c *Client) GetAggregationProperties(ctx context.Context, blueprint string) (map[string]AggregationProperty, error) {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(blueprint))
	raw, err := c.aggregationPropertiesRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	properties, err := decodeAggregationProperties(raw)
	if err != nil {
		return nil, err
	}
	if properties == nil {
		properties = map[string]AggregationProperty{}
	}
	return properties, nil
}

// PatchAggregationProperties sends one PATCH of the given keys (a nil value removes the key) and returns the
// aggregation properties of the blueprint in the response. The returned map is nil, with no error, when the
// response does not carry it: the caller reads the blueprint then.
func (c *Client) PatchAggregationProperties(ctx context.Context, blueprint string, properties map[string]*AggregationProperty) (map[string]AggregationProperty, error) {
	path := fmt.Sprintf("/v1/blueprints/%s", url.PathEscape(blueprint))
	raw, err := c.aggregationPropertiesRequest(ctx, http.MethodPatch, path, AggregationPropertiesPatchBody(properties))
	if err != nil {
		return nil, err
	}
	stored, decodeErr := decodeAggregationProperties(raw)
	if decodeErr != nil {
		stored = nil // the write is done; the caller reads the blueprint back
	}
	return stored, nil
}

// decodeAggregationProperties decodes .blueprint.aggregationProperties. It returns a nil map when the
// response has no blueprint.
func decodeAggregationProperties(raw []byte) (map[string]AggregationProperty, error) {
	var envelope struct {
		Blueprint *struct {
			AggregationProperties map[string]json.RawMessage `json:"aggregationProperties"`
		} `json:"blueprint"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding blueprint response: %w", err)
	}
	if envelope.Blueprint == nil {
		return nil, errors.New("blueprint response has no blueprint")
	}
	out := make(map[string]AggregationProperty, len(envelope.Blueprint.AggregationProperties))
	for key, value := range envelope.Blueprint.AggregationProperties {
		if strings.TrimSpace(string(value)) == "null" {
			continue
		}
		var property AggregationProperty
		if err := json.Unmarshal(value, &property); err != nil {
			return nil, fmt.Errorf("decoding aggregation property %q: %w", key, err)
		}
		out[key] = property
	}
	return out, nil
}

func (c *Client) aggregationPropertiesRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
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
	var lastRateLimit error
	for attempt := 1; ; attempt++ {
		status, header, raw, err := c.aggregationPropertiesRoundTrip(ctx, method, path, encoded)
		if err != nil {
			if !idempotent || attempt >= aggregationPropertiesMaxAttempts {
				return nil, err
			}
			if waitErr := aggregationPropertiesWait(ctx, aggregationPropertiesRetryDelay(attempt, nil), lastRateLimit); waitErr != nil {
				return nil, waitErr
			}
			continue
		}

		switch {
		case status >= 200 && status < 300:
			return raw, nil
		case status == http.StatusUnauthorized && c.staticToken == "" && !reauthenticated:
			reauthenticated = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		case status == http.StatusTooManyRequests && attempt < aggregationPropertiesMaxAttempts:
			lastRateLimit = aggregationPropertiesAPIErrorFrom(status, header, raw)
			if waitErr := aggregationPropertiesWait(ctx, aggregationPropertiesRetryDelay(attempt, header), lastRateLimit); waitErr != nil {
				return nil, waitErr
			}
			continue
		case idempotent && attempt < aggregationPropertiesMaxAttempts && (status == http.StatusInternalServerError ||
			status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout):
			if waitErr := aggregationPropertiesWait(ctx, aggregationPropertiesRetryDelay(attempt, nil), nil); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		return nil, aggregationPropertiesAPIErrorFrom(status, header, raw)
	}
}

func (c *Client) aggregationPropertiesRoundTrip(ctx context.Context, method, path string, body []byte) (int, http.Header, []byte, error) {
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

func aggregationPropertiesAPIErrorFrom(status int, header http.Header, raw []byte) *AggregationPropertiesAPIError {
	var envelope struct {
		Message   string `json:"message"`
		ErrorCode string `json:"error"`
	}
	_ = json.Unmarshal(raw, &envelope)
	message := envelope.Message
	if message == "" {
		message = envelope.ErrorCode
	}
	return &AggregationPropertiesAPIError{StatusCode: status, Message: message, TraceID: header.Get("X-Trace-Id")}
}

// aggregationPropertiesRetryDelay honours Retry-After (seconds or an HTTP date) and x-ratelimit-reset (seconds)
// when present and falls back to exponential backoff of 1, 2, 4, 8 and 16 seconds. The headers are optional:
// some routes send none. One wait is at most aggregationPropertiesMaxWait seconds.
func aggregationPropertiesRetryDelay(attempt int, header http.Header) time.Duration {
	limit := time.Duration(aggregationPropertiesMaxWait) * aggregationPropertiesSecond
	if header != nil {
		if value := strings.TrimSpace(header.Get("Retry-After")); value != "" {
			if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
				return min(time.Duration(seconds)*aggregationPropertiesSecond, limit)
			}
			if when, err := http.ParseTime(value); err == nil {
				return min(max(time.Until(when), 0), limit)
			}
		}
		if value := strings.TrimSpace(header.Get("X-RateLimit-Reset")); value != "" {
			if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
				return min(time.Duration(seconds)*aggregationPropertiesSecond, limit)
			}
		}
	}
	return min(aggregationPropertiesSecond<<(attempt-1), limit)
}

// aggregationPropertiesWait sleeps for delay. When the context ends first it returns the context error, wrapped
// with the last 429 when there was one.
func aggregationPropertiesWait(ctx context.Context, delay time.Duration, last error) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		if last != nil {
			return fmt.Errorf("%w (last response: %s)", ctx.Err(), last.Error())
		}
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
