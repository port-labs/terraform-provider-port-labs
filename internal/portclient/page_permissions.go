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

// Retry bounds for the page permissions endpoint. The shared request function keeps no status code
// and never retries 429, so this endpoint has its own.
const (
	pagePermissionsMax429Attempts = 6
	pagePermissionsMax5xxAttempts = 3
	pagePermissionsMaxWait        = 60 * time.Second
	pagePermissionsMaxBackoff     = 30 * time.Second
)

// pagePermissionsBaseDelay is the first backoff step when Port sends no retry header.
// Unit tests replace it and pagePermissionsSleep.
var pagePermissionsBaseDelay = time.Second

// pagePermissionsSleep waits for d or until ctx ends.
var pagePermissionsSleep = func(ctx context.Context, d time.Duration) error {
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

// ErrPagePermissionsResponse marks a successful response whose body cannot be used.
var ErrPagePermissionsResponse = errors.New("port: unusable page permissions response")

// PagePermissionsScope holds the principals of one scope (read or update) as Port returns them.
// A missing list decodes to nil.
type PagePermissionsScope struct {
	Users []string `json:"users,omitempty"`
	Roles []string `json:"roles,omitempty"`
	Teams []string `json:"teams,omitempty"`
}

// PagePermissions is the permissions object of one page. A missing scope decodes to nil.
type PagePermissions struct {
	Read   *PagePermissionsScope `json:"read,omitempty"`
	Update *PagePermissionsScope `json:"update,omitempty"`
}

// PagePermissionsScopePatch is the write body of one scope. A nil pointer leaves the list out of the
// request, so Port keeps it; a pointer to an empty slice sends [] and clears the list.
type PagePermissionsScopePatch struct {
	Users *[]string `json:"users,omitempty"`
	Roles *[]string `json:"roles,omitempty"`
	Teams *[]string `json:"teams,omitempty"`
}

// PagePermissionsPatch is the PATCH body: only the scopes and lists to replace.
type PagePermissionsPatch struct {
	Read   *PagePermissionsScopePatch `json:"read,omitempty"`
	Update *PagePermissionsScopePatch `json:"update,omitempty"`
}

// PagePermissionsList returns a pointer to a non-nil copy of values, so that an empty list is sent as [].
func PagePermissionsList(values []string) *[]string {
	out := make([]string, len(values))
	copy(out, values)
	return &out
}

// Empty reports whether the patch sends nothing.
func (p PagePermissionsPatch) Empty() bool {
	return (p.Read == nil || *p.Read == PagePermissionsScopePatch{}) &&
		(p.Update == nil || *p.Update == PagePermissionsScopePatch{})
}

// PagePermissionsAPIError is an unsuccessful response of the page permissions endpoint.
// Unknown fields of the error body are ignored.
type PagePermissionsAPIError struct {
	StatusCode int
	Message    string
	TraceID    string
}

func (e *PagePermissionsAPIError) Error() string {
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
func (e *PagePermissionsAPIError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}

// GetPagePermissions reads the permissions of a page.
func (c *Client) GetPagePermissions(ctx context.Context, pageIdentifier string) (*PagePermissions, error) {
	// The identifier is one escaped path segment, so a "/" in it stays inside the segment.
	path := "/v1/pages/" + url.PathEscape(pageIdentifier) + "/permissions"
	raw, err := c.pagePermissionsRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return decodePagePermissions(raw)
}

// PatchPagePermissions replaces the lists named in patch and returns the permissions Port stored.
func (c *Client) PatchPagePermissions(ctx context.Context, pageIdentifier string, patch PagePermissionsPatch) (*PagePermissions, error) {
	// The identifier is one escaped path segment, so a "/" in it stays inside the segment.
	path := "/v1/pages/" + url.PathEscape(pageIdentifier) + "/permissions"
	raw, err := c.pagePermissionsRequest(ctx, http.MethodPatch, path, patch)
	if err != nil {
		return nil, err
	}
	return decodePagePermissions(raw)
}

func decodePagePermissions(raw []byte) (*PagePermissions, error) {
	var envelope struct {
		OK          *bool            `json:"ok"`
		Permissions *PagePermissions `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPagePermissionsResponse, err)
	}
	if envelope.OK != nil && !*envelope.OK {
		return nil, fmt.Errorf("%w: ok is false", ErrPagePermissionsResponse)
	}
	if envelope.Permissions == nil {
		return &PagePermissions{}, nil
	}
	return envelope.Permissions, nil
}

// pagePermissionsRequest sends one request with bounded retries: 429 on every method, 5xx and transport
// errors on GET and PATCH (a sent list is absolute, so a repeat is harmless), and one token refresh on 401.
// The body is encoded again for every attempt.
func (c *Client) pagePermissionsRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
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
	idempotent := method == http.MethodGet || method == http.MethodPatch
	refreshed := false
	attempts429, attempts5xx := 0, 0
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
			attempts5xx++
			if !idempotent || attempts5xx >= pagePermissionsMax5xxAttempts {
				return nil, fmt.Errorf("calling Port API: %w", err)
			}
			if err := pagePermissionsSleep(ctx, pagePermissionsBackoff(attempts5xx)); err != nil {
				return nil, err
			}
			continue
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		status := resp.StatusCode
		if status >= 200 && status < 300 {
			if readErr != nil {
				return nil, fmt.Errorf("%w: reading body: %w", ErrPagePermissionsResponse, readErr)
			}
			return raw, nil
		}

		apiErr := pagePermissionsError(status, raw, resp.Header.Get("X-Trace-Id"))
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
			if attempts429 >= pagePermissionsMax429Attempts {
				return nil, apiErr
			}
			wait := pagePermissionsRetryWait(resp.Header, attempts429)
			if err := pagePermissionsSleep(ctx, wait); err != nil {
				return nil, err
			}
		case status >= 500 && idempotent:
			attempts5xx++
			if attempts5xx >= pagePermissionsMax5xxAttempts {
				return nil, apiErr
			}
			if err := pagePermissionsSleep(ctx, pagePermissionsBackoff(attempts5xx)); err != nil {
				return nil, err
			}
		default:
			return nil, apiErr
		}
	}
}

func pagePermissionsError(status int, raw []byte, traceID string) *PagePermissionsAPIError {
	var body struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &body)
	msg := body.Message
	if msg == "" {
		msg = body.Error
	}
	return &PagePermissionsAPIError{StatusCode: status, Message: msg, TraceID: traceID}
}

// pagePermissionsBackoff is the exponential wait after the given number of failed attempts (1 s, 2 s, 4 s, …, 30 s).
func pagePermissionsBackoff(failed int) time.Duration {
	if failed < 1 {
		failed = 1
	}
	d := time.Duration(float64(pagePermissionsBaseDelay) * math.Pow(2, float64(failed-1)))
	if d > pagePermissionsMaxBackoff || d <= 0 {
		d = pagePermissionsMaxBackoff
	}
	return d
}

// pagePermissionsRetryWait is the wait before repeating a 429: Retry-After seconds, else the
// x-ratelimit-reset seconds, else exponential backoff. The headers are never required.
func pagePermissionsRetryWait(h http.Header, failed int) time.Duration {
	for _, name := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		value := strings.TrimSpace(h.Get(name))
		if value == "" {
			continue
		}
		if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
			wait := time.Duration(seconds * float64(time.Second))
			if wait > pagePermissionsMaxWait {
				wait = pagePermissionsMaxWait
			}
			return wait
		}
	}
	return pagePermissionsBackoff(failed)
}
