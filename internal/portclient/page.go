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

const (
	pageMaxAttempts = 4
	pageRetryBase   = 100 * time.Millisecond
	pageRetryMax    = 2 * time.Second
)

// Port creates the moderator role of a new blueprint in the background. A page that refers to the blueprint is
// answered with HTTP 404 "Role with name ... was not found" until the role exists, so that one error is retried for a
// bounded time. They are variables so that a test can shorten them.
var (
	pageRolePropagationWait     = 60 * time.Second
	pageRolePropagationInterval = 2 * time.Second
)

func isPageRolePropagation(err *PageError) bool {
	return err.StatusCode == http.StatusNotFound && strings.Contains(err.Message, "Role with name")
}

// PageError describes an unsuccessful page API response.
type PageError struct {
	StatusCode int
	ErrorCode  string
	Message    string
	TraceID    string
}

func (e *PageError) Error() string {
	message := e.Message
	if message == "" {
		message = e.ErrorCode
	}
	if message == "" {
		message = http.StatusText(e.StatusCode)
	}
	if e.TraceID != "" {
		return fmt.Sprintf("Port page API HTTP %d: %s (trace_id=%s)", e.StatusCode, message, e.TraceID)
	}
	return fmt.Sprintf("Port page API HTTP %d: %s", e.StatusCode, message)
}

// Is preserves the shared client's not-found and conflict sentinel semantics.
func (e *PageError) Is(target error) bool {
	return (e.StatusCode == http.StatusNotFound && target == ErrNotFound) ||
		(e.StatusCode == http.StatusConflict && target == ErrConflict)
}

// GetPage reads the raw page object by identifier.
func (c *Client) GetPage(ctx context.Context, identifier string) (map[string]any, error) {
	raw, err := c.pageDo(ctx, http.MethodGet, pagePath(identifier), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageDecode(raw)
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, errors.New("port API returned a page response without a page")
	}
	return page, nil
}

// CreatePage creates a page. An ambiguous server failure is returned to the caller
// without replaying the POST; only the caller can decide whether recovery is safe.
func (c *Client) CreatePage(ctx context.Context, body map[string]any) (map[string]any, error) {
	_, err := c.pageDo(ctx, http.MethodPost, "/v1/pages", body)
	if err != nil {
		return nil, err
	}
	// POST has no response-body schema; callers refresh the created page.
	return nil, nil
}

// PatchPage applies the supplied partial page body.
func (c *Client) PatchPage(ctx context.Context, identifier string, body map[string]any) (map[string]any, error) {
	_, err := c.pageDo(ctx, http.MethodPatch, pagePath(identifier), body)
	if err != nil {
		return nil, err
	}
	// PATCH returns an identifier, not the updated page.
	return nil, nil
}

// DeletePage removes a page; an already missing page is considered deleted.
func (c *Client) DeletePage(ctx context.Context, identifier string) error {
	_, err := c.pageDo(ctx, http.MethodDelete, pagePath(identifier), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func pagePath(identifier string) string {
	// PathEscape leaves dot segments unchanged, so escape them explicitly.
	escaped := url.PathEscape(identifier)
	if identifier == "." || identifier == ".." {
		escaped = strings.Repeat("%2E", len(identifier))
	}
	return "/v1/pages/" + escaped
}

// A successful write may omit the page; the caller must refresh it with GET.
func pageDecode(raw []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var envelope struct {
		OK   *bool          `json:"ok"`
		Page map[string]any `json:"page"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decoding page response: %w", err)
	}
	if envelope.OK != nil && !*envelope.OK {
		return nil, errors.New("port API returned a non-ok page response")
	}
	return envelope.Page, nil
}

func (c *Client) pageDo(ctx context.Context, method, path string, body map[string]any) ([]byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding page request: %w", err)
		}
	}
	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	refreshed := false
	roleDeadline := time.Now().Add(pageRolePropagationWait)
	for attempt := 0; attempt < pageMaxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(encoded))
		if err != nil {
			return nil, fmt.Errorf("creating page request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("calling Port page API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("reading page response: %w", readErr)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return raw, nil
		}
		var serverError ServerError
		_ = json.Unmarshal(raw, &serverError)
		pageErr := &PageError{
			StatusCode: resp.StatusCode,
			ErrorCode:  serverError.ErrorCode,
			Message:    serverError.Message,
			TraceID:    resp.Header.Get("X-Trace-Id"),
		}
		if resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" && !refreshed && attempt+1 < pageMaxAttempts {
			c.tokenMu.Lock()
			if c.accessToken == token {
				c.accessToken = ""
				c.tokenExpiry = time.Time{}
			}
			c.tokenMu.Unlock()
			token, err = c.bearerToken(ctx)
			if err != nil {
				return nil, fmt.Errorf("refreshing page API token: %w", err)
			}
			refreshed = true
			continue
		}
		if isPageRolePropagation(pageErr) && time.Now().Before(roleDeadline) {
			timer := time.NewTimer(pageRolePropagationInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			attempt-- // waiting for the role does not use one of the rate-limit attempts
			continue
		}
		retry := resp.StatusCode == http.StatusTooManyRequests ||
			(resp.StatusCode >= 500 && resp.StatusCode <= 599 && (method == http.MethodGet || method == http.MethodDelete))
		if !retry || attempt+1 == pageMaxAttempts {
			return nil, pageErr
		}
		retryAfter := resp.Header.Get("Retry-After")
		if retryAfter == "" {
			retryAfter = resp.Header.Get("X-RateLimit-Reset")
		}
		delay := pageRetryDelay(retryAfter, attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, errors.New("page request exhausted retries")
}

func pageRetryDelay(retryAfter string, attempt int) time.Duration {
	delay := pageRetryBase * time.Duration(1<<attempt)
	if seconds, err := strconv.ParseInt(strings.TrimSpace(retryAfter), 10, 64); err == nil && seconds >= 0 {
		if seconds >= int64(pageRetryMax/time.Second) {
			return pageRetryMax
		}
		delay = time.Duration(seconds) * time.Second
	} else if date, err := http.ParseTime(retryAfter); err == nil {
		delay = time.Until(date)
	}
	if delay < 0 {
		return 0
	}
	if delay > pageRetryMax {
		return pageRetryMax
	}
	return delay
}
