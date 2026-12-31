// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Retry bounds for the action permissions endpoint. The shared request function keeps no status code and
// never retries 429, so this endpoint has its own loop.
const (
	actionPermissionsMax429Attempts      = 6
	actionPermissionsMaxTransientRetries = 3
	actionPermissionsMaxNotFoundAttempts = 16
	actionPermissionsMaxWait             = 30 * time.Second
	actionPermissionsMaxBackoff          = 10 * time.Second
	actionPermissionsMaxNotFoundWait     = 5 * time.Second
)

// actionPermissionsBaseDelay is the first backoff step when Port sends no retry header, and
// actionPermissionsNotFoundStep is the step of the Create-path 404 wait (step x attempt, at most
// actionPermissionsMaxNotFoundWait). Port creates the permissions of a new action asynchronously and can
// answer 404 for several seconds, so the Create path waits about a minute in total.
// Unit tests replace both and actionPermissionsSleep.
var (
	actionPermissionsBaseDelay    = 500 * time.Millisecond
	actionPermissionsNotFoundStep = 250 * time.Millisecond
)

// actionPermissionsSleep waits for d or until ctx ends.
var actionPermissionsSleep = func(ctx context.Context, d time.Duration) error {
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

// ErrActionPermissionsResponse marks a successful response whose body cannot be used.
var ErrActionPermissionsResponse = errors.New("port: unusable action permissions response")

// errActionPermissionsNotOK marks a 2xx response whose envelope says ok:false. The Create path repeats it like a
// 404: the permissions of a just-created action are not ready yet.
var errActionPermissionsNotOK = errors.New("ok is false")

// actionPermissionsNotFoundWait is the wait before the next Create-path attempt after the given number of failures.
func actionPermissionsNotFoundWait(failed int) time.Duration {
	wait := time.Duration(failed) * actionPermissionsNotFoundStep
	if wait > actionPermissionsMaxNotFoundWait || wait <= 0 {
		wait = actionPermissionsMaxNotFoundWait
	}
	return wait
}

// actionPermissionsRetryNotOK runs fn once, or on the Create path (retry) again while it fails with an ok:false
// envelope, at most actionPermissionsMaxNotFoundAttempts times.
func actionPermissionsRetryNotOK(ctx context.Context, retry bool, fn func() error) error {
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil || !retry || !errors.Is(err, errActionPermissionsNotOK) || attempt >= actionPermissionsMaxNotFoundAttempts {
			return err
		}
		if sleepErr := actionPermissionsSleep(ctx, actionPermissionsNotFoundWait(attempt)); sleepErr != nil {
			return sleepErr
		}
	}
}

// ActionPermissionsSide is one of the two permission sides (execute, approve) as Port returns it.
// A key Port leaves out or sends as null decodes to its zero value; Policy keeps the raw JSON
// (empty, "null" or an object). OwnedByTeam is only sent for the execute side.
type ActionPermissionsSide struct {
	Users       []string        `json:"users"`
	Roles       []string        `json:"roles"`
	Teams       []string        `json:"teams"`
	OwnedByTeam bool            `json:"ownedByTeam"`
	Policy      json.RawMessage `json:"policy"`
}

// ActionPermissions is the permissions object of one action.
type ActionPermissions struct {
	Execute ActionPermissionsSide `json:"execute"`
	Approve ActionPermissionsSide `json:"approve"`
}

// ActionPermissionsSidePatch is the write body of one side. A nil field is left out of the request, so Port
// keeps it; a pointer to an empty slice sends [] and clears the list; a policy of JSON null clears the policy.
type ActionPermissionsSidePatch struct {
	Users       *[]string        `json:"users,omitempty"`
	Roles       *[]string        `json:"roles,omitempty"`
	Teams       *[]string        `json:"teams,omitempty"`
	OwnedByTeam *bool            `json:"ownedByTeam,omitempty"`
	Policy      *json.RawMessage `json:"policy,omitempty"`
}

// ActionPermissionsPatch is the PATCH body: only the sides and keys to write.
type ActionPermissionsPatch struct {
	Execute *ActionPermissionsSidePatch `json:"execute,omitempty"`
	Approve *ActionPermissionsSidePatch `json:"approve,omitempty"`
}

// ActionPermissionsList returns a pointer to a non-nil copy of values, so that an empty list is sent as [].
func ActionPermissionsList(values []string) *[]string {
	out := make([]string, len(values))
	copy(out, values)
	return &out
}

// ActionPermissionsPolicy returns the policy value of a patch: raw JSON for an object, JSON null for nil.
func ActionPermissionsPolicy(raw []byte) *json.RawMessage {
	value := json.RawMessage("null")
	if len(raw) > 0 {
		value = append(json.RawMessage(nil), raw...)
	}
	return &value
}

func (s ActionPermissionsSidePatch) empty() bool {
	return s.Users == nil && s.Roles == nil && s.Teams == nil && s.OwnedByTeam == nil && s.Policy == nil
}

// Empty reports whether the patch sends nothing.
func (p ActionPermissionsPatch) Empty() bool {
	return (p.Execute == nil || p.Execute.empty()) && (p.Approve == nil || p.Approve.empty())
}

// ActionPermissionsError is an unsuccessful response of the action permissions endpoint.
// Unknown fields of the error body are ignored.
type ActionPermissionsError struct {
	StatusCode int
	Message    string
	TraceID    string
}

func (e *ActionPermissionsError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = fmt.Sprintf("Port API returned HTTP %d", e.StatusCode)
	}
	if e.TraceID != "" {
		return fmt.Sprintf("%s (HTTP %d, trace_id=%s)", msg, e.StatusCode, e.TraceID)
	}
	return fmt.Sprintf("%s (HTTP %d)", msg, e.StatusCode)
}

// Is makes a 404 match ErrNotFound.
func (e *ActionPermissionsError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}

// actionPermissionsPath is the permissions path of an action: the identifier is one escaped path segment.
func actionPermissionsPath(actionIdentifier string) string {
	return "/v1/actions/" + url.PathEscape(actionIdentifier) + "/permissions"
}

// GetActionPermissions reads the permissions of an action. A 404 is returned as it is and never retried.
func (c *Client) GetActionPermissions(ctx context.Context, actionIdentifier string) (*ActionPermissions, error) {
	return c.getActionPermissions(ctx, actionIdentifier, false)
}

// GetActionPermissionsOnCreate reads the permissions on the Create path, before the PATCH (to complete the body) and
// right after it. A just-created action can still answer 404 for a short time, so a 404 is retried a bounded number
// of times.
func (c *Client) GetActionPermissionsOnCreate(ctx context.Context, actionIdentifier string) (*ActionPermissions, error) {
	return c.getActionPermissions(ctx, actionIdentifier, true)
}

func (c *Client) getActionPermissions(ctx context.Context, actionIdentifier string, retryNotFound bool) (*ActionPermissions, error) {
	var permissions *ActionPermissions
	err := actionPermissionsRetryNotOK(ctx, retryNotFound, func() error {
		raw, err := c.actionPermissionsRequest(ctx, http.MethodGet, actionPermissionsPath(actionIdentifier), nil, retryNotFound)
		if err != nil {
			return err
		}
		permissions, err = decodeActionPermissions(raw)
		return err
	})
	if err != nil {
		return nil, err
	}
	return permissions, nil
}

// PatchActionPermissions writes the keys named in patch. Port documents no 2xx body, so nothing is
// returned: the caller reads the permissions again.
func (c *Client) PatchActionPermissions(ctx context.Context, actionIdentifier string, patch ActionPermissionsPatch) error {
	return c.patchActionPermissions(ctx, actionIdentifier, patch, false)
}

// PatchActionPermissionsOnCreate is the Create-path PATCH: a 404 of a just-created action is retried a bounded
// number of times.
func (c *Client) PatchActionPermissionsOnCreate(ctx context.Context, actionIdentifier string, patch ActionPermissionsPatch) error {
	return c.patchActionPermissions(ctx, actionIdentifier, patch, true)
}

func (c *Client) patchActionPermissions(ctx context.Context, actionIdentifier string, patch ActionPermissionsPatch, retryNotFound bool) error {
	return actionPermissionsRetryNotOK(ctx, retryNotFound, func() error {
		raw, err := c.actionPermissionsRequest(ctx, http.MethodPatch, actionPermissionsPath(actionIdentifier), patch, retryNotFound)
		if err != nil {
			return err
		}
		// The body is ignored, except an explicit ok:false.
		var envelope struct {
			OK *bool `json:"ok"`
		}
		if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &envelope) == nil && envelope.OK != nil && !*envelope.OK {
			return fmt.Errorf("%w: %w", ErrActionPermissionsResponse, errActionPermissionsNotOK)
		}
		return nil
	})
}

// decodeActionPermissions decodes a GET body: {"ok":true,"permissions":{"execute":{},"approve":{}}}, or the two
// sides at the top level. An empty or non-JSON body, and ok:false, are errors.
func decodeActionPermissions(raw []byte) (*ActionPermissions, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%w: empty body", ErrActionPermissionsResponse)
	}
	var envelope struct {
		OK          *bool              `json:"ok"`
		Permissions *ActionPermissions `json:"permissions"`
		Execute     *json.RawMessage   `json:"execute"`
		Approve     *json.RawMessage   `json:"approve"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrActionPermissionsResponse, err)
	}
	if envelope.OK != nil && !*envelope.OK {
		return nil, fmt.Errorf("%w: %w", ErrActionPermissionsResponse, errActionPermissionsNotOK)
	}
	if envelope.Permissions != nil {
		return envelope.Permissions, nil
	}
	if envelope.Execute != nil || envelope.Approve != nil {
		var top ActionPermissions
		if err := json.Unmarshal(raw, &top); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrActionPermissionsResponse, err)
		}
		return &top, nil
	}
	return nil, fmt.Errorf("%w: no permissions in the body", ErrActionPermissionsResponse)
}

// actionPermissionsRequest sends one request with bounded retries: 429 on every call, transport errors and
// 502/503/504 on GET only, a 404 on the Create path only (retryNotFound), and one token refresh on 401.
// A PATCH is never repeated for any other status. The body is encoded again for every attempt.
func (c *Client) actionPermissionsRequest(ctx context.Context, method, path string, body any, retryNotFound bool) ([]byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}
	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	refreshed := false
	attempts429, transient, notFound := 0, 0, 0
	for {
		var reqBody io.Reader
		if encoded != nil {
			reqBody = bytes.NewReader(encoded)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			transient++
			if method != http.MethodGet || transient >= actionPermissionsMaxTransientRetries {
				return nil, fmt.Errorf("calling Port API: %w", err)
			}
			if err := actionPermissionsSleep(ctx, actionPermissionsBackoff(transient)); err != nil {
				return nil, err
			}
			continue
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		status := resp.StatusCode
		if status >= 200 && status < 300 {
			if readErr != nil {
				return nil, fmt.Errorf("%w: reading body: %w", ErrActionPermissionsResponse, readErr)
			}
			return raw, nil
		}

		apiErr := actionPermissionsError(status, raw, resp.Header.Get("X-Trace-Id"))
		switch {
		case status == http.StatusUnauthorized && c.staticToken == "" && !refreshed:
			refreshed = true
			c.tokenMu.Lock()
			if c.accessToken == token {
				c.accessToken = ""
				c.tokenExpiry = time.Time{}
			}
			c.tokenMu.Unlock()
			token, err = c.bearerToken(ctx)
			if err != nil {
				return nil, err
			}
		case status == http.StatusTooManyRequests:
			attempts429++
			if attempts429 >= actionPermissionsMax429Attempts {
				return nil, apiErr
			}
			if err := actionPermissionsSleep(ctx, actionPermissionsRetryWait(resp.Header, attempts429)); err != nil {
				return nil, err
			}
		case status == http.StatusNotFound && retryNotFound:
			notFound++
			if notFound >= actionPermissionsMaxNotFoundAttempts {
				return nil, apiErr
			}
			if err := actionPermissionsSleep(ctx, actionPermissionsNotFoundWait(notFound)); err != nil {
				return nil, err
			}
		case method == http.MethodGet && (status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout):
			transient++
			if transient >= actionPermissionsMaxTransientRetries {
				return nil, apiErr
			}
			if err := actionPermissionsSleep(ctx, actionPermissionsBackoff(transient)); err != nil {
				return nil, err
			}
		default:
			return nil, apiErr
		}
	}
}

func actionPermissionsError(status int, raw []byte, traceID string) *ActionPermissionsError {
	var body struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &body)
	msg := body.Message
	if msg == "" {
		msg = body.Error
	}
	return &ActionPermissionsError{StatusCode: status, Message: msg, TraceID: traceID}
}

// actionPermissionsBackoff is the exponential wait after the given number of failed attempts
// (0.5 s, 1 s, 2 s, ..., 10 s).
func actionPermissionsBackoff(failed int) time.Duration {
	if failed < 1 {
		failed = 1
	}
	d := time.Duration(float64(actionPermissionsBaseDelay) * math.Pow(2, float64(failed-1)))
	if d > actionPermissionsMaxBackoff || d <= 0 {
		d = actionPermissionsMaxBackoff
	}
	return d
}

// actionPermissionsRetryWait is the wait before repeating a 429: Retry-After seconds, else the
// X-Ratelimit-Reset seconds, else exponential backoff. The headers are never required.
func actionPermissionsRetryWait(h http.Header, failed int) time.Duration {
	for _, name := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		value := strings.TrimSpace(h.Get(name))
		if value == "" {
			continue
		}
		if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
			wait := time.Duration(seconds * float64(time.Second))
			if wait > actionPermissionsMaxWait {
				wait = actionPermissionsMaxWait
			}
			return wait
		}
	}
	return actionPermissionsBackoff(failed)
}
