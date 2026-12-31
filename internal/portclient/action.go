// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Action is the wire representation of an action or automation (/v1/actions). The four union-shaped keys stay raw JSON
// so the provider decodes them against its own schema; keys the provider does not manage (such as the observed `id`)
// are ignored.
type Action struct {
	Identifier            string          `json:"identifier"`
	Title                 *string         `json:"title,omitempty"`
	Icon                  *string         `json:"icon,omitempty"`
	Description           *string         `json:"description,omitempty"`
	Trigger               json.RawMessage `json:"trigger,omitempty"`
	InvocationMethod      json.RawMessage `json:"invocationMethod,omitempty"`
	RequiredApproval      json.RawMessage `json:"requiredApproval,omitempty"`
	ApprovalNotification  json.RawMessage `json:"approvalNotification,omitempty"`
	Publish               *bool           `json:"publish,omitempty"`
	AllowAnyoneToViewRuns *bool           `json:"allowAnyoneToViewRuns,omitempty"`
	CreatedAt             *string         `json:"createdAt,omitempty"`
	CreatedBy             *string         `json:"createdBy,omitempty"`
	UpdatedAt             *string         `json:"updatedAt,omitempty"`
	UpdatedBy             *string         `json:"updatedBy,omitempty"`
}

// ActionListFilter holds the query parameters of GET /v1/actions. Slices are sent as repeated parameters; zero values are
// not sent.
type ActionListFilter struct {
	ActionIdentifiers             []string
	BlueprintIdentifiers          []string
	Operations                    []string
	Published                     *bool
	TriggerType                   string
	TriggerEvents                 []string
	TriggerEventActionIdentifiers []string
	Version                       string
}

// errActionTransport marks a request that failed below HTTP: the connection broke, timed out or was cut while the
// response was read, so Port may have handled it.
var errActionTransport = errors.New("port: transport failure")

// ErrActionResponseIncomplete means a response had no body or not the {ok, action} envelope. After a write it tells the
// caller to read the action back.
var ErrActionResponseIncomplete = errors.New("port: action response is empty or not recognized")

// ErrActionListContinuation means the list response carries a continuation key, so one call did not return every action.
var ErrActionListContinuation = errors.New("port: the action list response has a continuation key; refusing to return a partial list")

// ActionAPIError is a non-2xx response of an action call.
type ActionAPIError struct {
	Status  int
	Code    string
	Message string
	TraceID string
}

func (e *ActionAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = "no message"
	}
	out := fmt.Sprintf("Port API returned HTTP %d: %s", e.Status, msg)
	if e.TraceID != "" {
		out += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return out
}

// Unwrap lets errors.Is match ErrNotFound (404) and ErrConflict (409).
func (e *ActionAPIError) Unwrap() error {
	switch e.Status {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	}
	return nil
}

// ActionAmbiguous reports whether a failed write may still have been applied: a transport error, a timeout or a 5xx.
// A response that rejects the request (4xx, including an exhausted 429) is not ambiguous.
func ActionAmbiguous(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *ActionAPIError
	if errors.As(err, &apiErr) {
		return apiErr.Status >= 500
	}
	return errors.Is(err, errActionTransport)
}

const (
	actionMaxAttempts = 5
	actionMaxWait     = 60 * time.Second
)

// actionBackoffBase and actionSleep are variables so tests in this package run the retry paths without real waiting.
var (
	actionBackoffBase = time.Second
	actionSleep       = func(ctx context.Context, d time.Duration) error {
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
)

type actionResponse struct {
	status int
	header http.Header
	body   []byte
}

// actionRetryWait is how long to wait before the next attempt after a 429: Retry-After (seconds or an HTTP date), else
// x-ratelimit-reset (seconds), else exponential backoff from actionBackoffBase with up to 20% jitter. Capped at 60s.
func actionRetryWait(attempt int, header http.Header) time.Duration {
	wait := time.Duration(-1)
	if v := strings.TrimSpace(header.Get("Retry-After")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
			wait = time.Duration(secs * float64(time.Second))
		} else if t, err := http.ParseTime(v); err == nil {
			wait = time.Until(t)
			if wait < 0 {
				wait = 0
			}
		}
	}
	if wait < 0 {
		if v := strings.TrimSpace(header.Get("x-ratelimit-reset")); v != "" {
			if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
				wait = time.Duration(secs * float64(time.Second))
			}
		}
	}
	if wait < 0 {
		wait = actionBackoffBase << (attempt - 1)
		wait += time.Duration(rand.Float64() * 0.2 * float64(wait)) //nolint:gosec // jitter only, not security relevant
	}
	if wait > actionMaxWait {
		wait = actionMaxWait
	}
	return wait
}

func actionError(resp *actionResponse) *ActionAPIError {
	var se ServerError
	_ = json.Unmarshal(resp.body, &se)
	apiErr := &ActionAPIError{Status: resp.status, Code: se.ErrorCode, Message: se.Message, TraceID: resp.header.Get("X-Trace-Id")}
	if apiErr.Message == "" {
		apiErr.Message = http.StatusText(resp.status)
	}
	return apiErr
}

// actionDo sends one action request. 429 is retried for every method, with or without rate-limit headers. A transport
// error and a 500, 502, 503 or 504 are retried for GET, PUT and DELETE only: a POST is sent once, because after one of
// those failures Port may or may not have created the action. A 401 refreshes the token once.
func (c *Client) actionDo(ctx context.Context, method, path string, body any) (*actionResponse, error) {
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

		httpResp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() == nil && attempt < actionMaxAttempts && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete) {
				if sleepErr := actionSleep(ctx, actionRetryWait(attempt, http.Header{})); sleepErr != nil {
					return nil, fmt.Errorf("calling Port API: %w: %w", errActionTransport, err)
				}
				continue
			}
			return nil, fmt.Errorf("calling Port API: %w: %w", errActionTransport, err)
		}
		raw, readErr := io.ReadAll(httpResp.Body)
		_ = httpResp.Body.Close()
		resp := &actionResponse{status: httpResp.StatusCode, header: httpResp.Header, body: raw}
		if readErr != nil {
			if ctx.Err() == nil && attempt < actionMaxAttempts && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete) {
				continue
			}
			return nil, fmt.Errorf("reading Port API response: %w: %w", errActionTransport, readErr)
		}

		status := resp.status
		if status == http.StatusUnauthorized && c.staticToken == "" && !refreshed {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			attempt--
			continue
		}
		if status == http.StatusTooManyRequests && attempt < actionMaxAttempts {
			wait := actionRetryWait(attempt, resp.header)
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait {
				return nil, actionError(resp)
			}
			if err := actionSleep(ctx, wait); err != nil {
				return nil, actionError(resp)
			}
			continue
		}
		if (status == http.StatusInternalServerError || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout) &&
			(method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete) && attempt < actionMaxAttempts {
			if err := actionSleep(ctx, actionRetryWait(attempt, http.Header{})); err != nil {
				return nil, actionError(resp)
			}
			continue
		}
		if status < 200 || status >= 300 {
			return nil, actionError(resp)
		}
		return resp, nil
	}
}

func decodeActionEnvelope(raw []byte) (*Action, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, ErrActionResponseIncomplete
	}
	var envelope struct {
		OK     *bool   `json:"ok"`
		Action *Action `json:"action"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrActionResponseIncomplete, err)
	}
	if envelope.OK == nil || !*envelope.OK || envelope.Action == nil || envelope.Action.Identifier == "" {
		return nil, ErrActionResponseIncomplete
	}
	return envelope.Action, nil
}

func actionPath(identifier string) string {
	return "/v1/actions/" + url.PathEscape(identifier)
}

// CreateAction posts a new action to Port. It is sent once: after an ambiguous failure the caller must not send it again.
func (c *Client) CreateAction(ctx context.Context, body map[string]any) (*Action, error) {
	resp, err := c.actionDo(ctx, http.MethodPost, "/v1/actions", body)
	if err != nil {
		return nil, err
	}
	return decodeActionEnvelope(resp.body)
}

// GetAction reads an action by identifier.
func (c *Client) GetAction(ctx context.Context, identifier string) (*Action, error) {
	resp, err := c.actionDo(ctx, http.MethodGet, actionPath(identifier), nil)
	if err != nil {
		return nil, err
	}
	return decodeActionEnvelope(resp.body)
}

// UpdateAction replaces an action (PUT with the complete definition).
func (c *Client) UpdateAction(ctx context.Context, identifier string, body map[string]any) (*Action, error) {
	resp, err := c.actionDo(ctx, http.MethodPut, actionPath(identifier), body)
	if err != nil {
		return nil, err
	}
	return decodeActionEnvelope(resp.body)
}

// DeleteAction removes an action; 404 is success.
func (c *Client) DeleteAction(ctx context.Context, identifier string) error {
	_, err := c.actionDo(ctx, http.MethodDelete, actionPath(identifier), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (f ActionListFilter) query() string {
	values := url.Values{}
	add := func(key string, items []string) {
		for _, item := range items {
			values.Add(key, item)
		}
	}
	add("action_identifier", f.ActionIdentifiers)
	add("blueprint_identifier", f.BlueprintIdentifiers)
	add("operation", f.Operations)
	if f.Published != nil {
		values.Set("published", strconv.FormatBool(*f.Published))
	}
	if f.TriggerType != "" {
		values.Set("trigger_type", f.TriggerType)
	}
	add("trigger_event", f.TriggerEvents)
	add("trigger_event_action_identifier", f.TriggerEventActionIdentifiers)
	if f.Version != "" {
		values.Set("version", f.Version)
	}
	return values.Encode()
}

// ListActions lists actions and automations. The route declares no pagination, so one call is the full list; a response
// with a continuation key is an error, never a truncated list.
func (c *Client) ListActions(ctx context.Context, filter ActionListFilter) ([]Action, error) {
	path := "/v1/actions"
	if q := filter.query(); q != "" {
		path += "?" + q
	}
	resp, err := c.actionDo(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(resp.body, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrActionResponseIncomplete, err)
	}
	for _, key := range []string{"next", "cursor", "hasMore", "nextPage", "offset"} {
		if _, present := envelope[key]; present {
			return nil, fmt.Errorf("%w (key %q)", ErrActionListContinuation, key)
		}
	}
	var ok bool
	if raw, present := envelope["ok"]; !present || json.Unmarshal(raw, &ok) != nil || !ok {
		return nil, ErrActionResponseIncomplete
	}
	rawActions, present := envelope["actions"]
	if !present {
		return nil, ErrActionResponseIncomplete
	}
	var actions []Action
	if err := json.Unmarshal(rawActions, &actions); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrActionResponseIncomplete, err)
	}
	return actions, nil
}
