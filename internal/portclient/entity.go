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

// Entity is the representation of a Port entity returned by the entity routes.
// Title and Icon are nil when Port omits them or returns null; an empty string
// is kept. Team is always a list (Port may return a string, a list or null).
// Properties and Relations keep each value exactly as Port sent it.
type Entity struct {
	Identifier string
	Title      *string
	Icon       *string
	Team       []string
	Properties map[string]json.RawMessage
	Relations  map[string]json.RawMessage
}

// UnmarshalJSON decodes an entity, accepting team as a string, a list or null.
func (e *Entity) UnmarshalJSON(data []byte) error {
	var raw struct {
		Identifier string                     `json:"identifier"`
		Title      *string                    `json:"title"`
		Icon       *string                    `json:"icon"`
		Team       json.RawMessage            `json:"team"`
		Properties map[string]json.RawMessage `json:"properties"`
		Relations  map[string]json.RawMessage `json:"relations"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	team, err := entityDecodeTeam(raw.Team)
	if err != nil {
		return err
	}
	*e = Entity{
		Identifier: raw.Identifier,
		Title:      raw.Title,
		Icon:       raw.Icon,
		Team:       team,
		Properties: raw.Properties,
		Relations:  raw.Relations,
	}
	return nil
}

func entityDecodeTeam(raw json.RawMessage) ([]string, error) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return nil, nil
	}
	if text[0] == '"' {
		var single string
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, fmt.Errorf("team is neither a string nor a list of strings: %w", err)
	}
	return many, nil
}

// EntityWriteOptions are the query parameters Port accepts on entity writes.
type EntityWriteOptions struct {
	// RunID links the write to an action run.
	RunID string
	// CreateMissingRelatedEntities makes Port create related entities that do not exist.
	CreateMissingRelatedEntities bool
}

func (o EntityWriteOptions) values() url.Values {
	query := url.Values{}
	if o.CreateMissingRelatedEntities {
		query.Set("create_missing_related_entities", "true")
	}
	if o.RunID != "" {
		query.Set("run_id", o.RunID)
	}
	return query
}

// EntityAPIError is an error response of the entity routes.
type EntityAPIError struct {
	StatusCode int
	Message    string
	TraceID    string
}

func (e *EntityAPIError) Error() string {
	text := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, e.Message)
	if e.TraceID != "" {
		text += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return text
}

// Unwrap maps 404 and 409 to the shared sentinels.
func (e *EntityAPIError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	default:
		return nil
	}
}

// EntityTransportError is a failure to send a request or to receive its response.
type EntityTransportError struct{ Err error }

func (e *EntityTransportError) Error() string { return fmt.Sprintf("calling Port API: %v", e.Err) }

// Unwrap returns the underlying error.
func (e *EntityTransportError) Unwrap() error { return e.Err }

// EntityUnusableResponseError reports a 2xx response whose body could not be
// read or does not hold an entity. The write was accepted.
type EntityUnusableResponseError struct {
	StatusCode int
	Err        error
}

func (e *EntityUnusableResponseError) Error() string {
	return fmt.Sprintf("Port API returned HTTP %d with an unusable body: %v", e.StatusCode, e.Err)
}

// Unwrap returns the underlying error.
func (e *EntityUnusableResponseError) Unwrap() error { return e.Err }

// EntityOutcomeUncertain reports whether a failed write may nevertheless have
// been applied: a 5xx, a transport failure or an unusable 2xx response. A 4xx
// rejection (including exhausted 429 retries) was not applied.
func EntityOutcomeUncertain(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *EntityAPIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500
	}
	var transport *EntityTransportError
	var unusable *EntityUnusableResponseError
	return errors.As(err, &transport) || errors.As(err, &unusable)
}

const (
	entityMaxThrottleAttempts = 6
	entityMaxServerAttempts   = 3
	entityMaxWait             = 60 * time.Second
	entityMaxBackoff          = 30 * time.Second
)

var (
	// entityBackoffBase is the first wait when Port gives no wait hint; it doubles up to entityMaxBackoff.
	entityBackoffBase = time.Second
	// entitySleep waits for d or until ctx ends. Tests replace it.
	entitySleep = func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
)

func entityCollectionPath(blueprint string) string {
	return "/v1/blueprints/" + url.PathEscape(blueprint) + "/entities"
}

func entityItemPath(blueprint, identifier string) string {
	return entityCollectionPath(blueprint) + "/" + url.PathEscape(identifier)
}

// CreateEntity creates an entity with upsert=false: an existing entity is a
// conflict (errors.Is(err, ErrConflict)), never overwritten. The request is
// sent once, whatever the outcome, except after a 429, which Port rejects
// before processing. body holds only the fields to send.
func (c *Client) CreateEntity(ctx context.Context, blueprint string, body map[string]any, opts EntityWriteOptions) (*Entity, error) {
	query := opts.values()
	query.Set("upsert", "false")
	status, raw, err := c.entityDo(ctx, http.MethodPost, entityCollectionPath(blueprint), query, body)
	if err != nil {
		return nil, err
	}
	return entityDecodeWritten(status, raw)
}

// PatchEntity updates only the fields in body; other fields and keys are untouched.
func (c *Client) PatchEntity(ctx context.Context, blueprint, identifier string, body map[string]any, opts EntityWriteOptions) (*Entity, error) {
	status, raw, err := c.entityDo(ctx, http.MethodPatch, entityItemPath(blueprint, identifier), opts.values(), body)
	if err != nil {
		return nil, err
	}
	return entityDecodeWritten(status, raw)
}

// GetEntity reads one entity.
func (c *Client) GetEntity(ctx context.Context, blueprint, identifier string) (*Entity, error) {
	status, raw, err := c.entityDo(ctx, http.MethodGet, entityItemPath(blueprint, identifier), nil, nil)
	if err != nil {
		return nil, err
	}
	return entityDecodeRead(status, raw)
}

// DeleteEntity deletes only this entity (delete_dependents=false). A missing
// entity is reported as ErrNotFound.
func (c *Client) DeleteEntity(ctx context.Context, blueprint, identifier, runID string) error {
	query := url.Values{"delete_dependents": {"false"}}
	if runID != "" {
		query.Set("run_id", runID)
	}
	_, _, err := c.entityDo(ctx, http.MethodDelete, entityItemPath(blueprint, identifier), query, nil)
	return err
}

// ListEntities reads every entity of a blueprint in one unpaginated call. A
// null element is returned as a nil entry.
func (c *Client) ListEntities(ctx context.Context, blueprint string) ([]*Entity, error) {
	status, raw, err := c.entityDo(ctx, http.MethodGet, entityCollectionPath(blueprint), nil, nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Entities []json.RawMessage `json:"entities"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, &EntityUnusableResponseError{StatusCode: status, Err: err}
	}
	out := make([]*Entity, 0, len(envelope.Entities))
	for _, item := range envelope.Entities {
		if strings.TrimSpace(string(item)) == "null" {
			out = append(out, nil)
			continue
		}
		var entity Entity
		if err := json.Unmarshal(item, &entity); err != nil {
			return nil, &EntityUnusableResponseError{StatusCode: status, Err: err}
		}
		out = append(out, &entity)
	}
	return out, nil
}

// entityDecodeRead decodes the entity of a response that must hold one.
func entityDecodeRead(status int, raw []byte) (*Entity, error) {
	var envelope struct {
		Entity *Entity `json:"entity"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, &EntityUnusableResponseError{StatusCode: status, Err: err}
	}
	if envelope.Entity == nil {
		return nil, &EntityUnusableResponseError{StatusCode: status, Err: errors.New("the response has no entity")}
	}
	return envelope.Entity, nil
}

// entityDecodeWritten decodes the response of an accepted write. A body that
// cannot be decoded or has no identifier is an unusable response: the write
// has been applied.
func entityDecodeWritten(status int, raw []byte) (*Entity, error) {
	entity, err := entityDecodeRead(status, raw)
	if err != nil {
		return nil, err
	}
	if entity.Identifier == "" {
		return nil, &EntityUnusableResponseError{StatusCode: status, Err: errors.New("the response entity has no identifier")}
	}
	return entity, nil
}

// entityDo sends one request and returns its status and body. It replays a
// 429 for every method; it replays a 5xx or a transport failure only for the
// idempotent methods; it sends a POST once otherwise. Waits end with ctx.
func (c *Client) entityDo(ctx context.Context, method, path string, query url.Values, body any) (int, []byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return 0, nil, fmt.Errorf("encoding entity request: %w", err)
		}
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	idempotent := method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete

	token, err := c.bearerToken(ctx)
	if err != nil {
		return 0, nil, err
	}
	throttled, failed, refreshed := 0, 0, false
	for {
		var reader io.Reader
		if encoded != nil {
			reader = bytes.NewReader(encoded)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return 0, nil, fmt.Errorf("creating entity request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			failed++
			if idempotent && failed < entityMaxServerAttempts && ctx.Err() == nil {
				if sleepErr := entitySleep(ctx, entityBackoff(failed)); sleepErr != nil {
					return 0, nil, &EntityTransportError{Err: sleepErr}
				}
				continue
			}
			return 0, nil, &EntityTransportError{Err: err}
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		traceID := resp.Header.Get("X-Trace-Id")
		status := resp.StatusCode

		if status >= 200 && status < 300 {
			if readErr != nil {
				return status, nil, &EntityUnusableResponseError{StatusCode: status, Err: readErr}
			}
			return status, raw, nil
		}

		apiErr := &EntityAPIError{StatusCode: status, TraceID: traceID}
		if readErr != nil {
			apiErr.Message = fmt.Sprintf("the response body could not be read: %v", readErr)
		} else {
			var envelope struct {
				Message string `json:"message"`
				Error   string `json:"error"`
			}
			_ = json.Unmarshal(raw, &envelope)
			apiErr.Message = envelope.Message
			if apiErr.Message == "" {
				apiErr.Message = envelope.Error
			}
		}
		if apiErr.Message == "" {
			apiErr.Message = http.StatusText(status)
		}

		if status == http.StatusUnauthorized && !refreshed && c.staticToken == "" {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			if token, err = c.bearerToken(ctx); err != nil {
				return 0, nil, err
			}
			continue
		}
		if status == http.StatusTooManyRequests {
			throttled++
			if throttled >= entityMaxThrottleAttempts {
				return status, nil, apiErr
			}
			if sleepErr := entitySleep(ctx, entityThrottleWait(resp.Header, time.Now(), throttled)); sleepErr != nil {
				return status, nil, apiErr
			}
			continue
		}
		if idempotent && status >= 500 {
			failed++
			if failed < entityMaxServerAttempts {
				if sleepErr := entitySleep(ctx, entityBackoff(failed)); sleepErr != nil {
					return status, nil, apiErr
				}
				continue
			}
		}
		return status, nil, apiErr
	}
}

// entityBackoff is the wait after the n-th failure (n starts at 1) when Port gives no hint.
func entityBackoff(n int) time.Duration {
	wait := entityBackoffBase
	for i := 1; i < n && wait < entityMaxBackoff; i++ {
		wait *= 2
	}
	return min(wait, entityMaxBackoff)
}

// entityThrottleWait is how long to wait before replaying a 429: Retry-After
// (seconds or an HTTP date), else x-ratelimit-reset (seconds, or epoch
// seconds when above 10^9), else exponential backoff. Headers are optional.
func entityThrottleWait(header http.Header, now time.Time, attempt int) time.Duration {
	wait := entityBackoff(attempt)
	if value := strings.TrimSpace(header.Get("Retry-After")); value != "" {
		if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
			wait = time.Duration(seconds) * time.Second
		} else if date, err := http.ParseTime(value); err == nil {
			wait = max(0, date.Sub(now))
		}
	} else if value := strings.TrimSpace(header.Get("X-RateLimit-Reset")); value != "" {
		if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
			if seconds > 1_000_000_000 {
				wait = max(0, time.Unix(seconds, 0).Sub(now))
			} else {
				wait = time.Duration(seconds) * time.Second
			}
		}
	}
	return min(wait, entityMaxWait)
}
