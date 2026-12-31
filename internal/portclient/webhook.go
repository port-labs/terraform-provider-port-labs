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

// Webhook is a Port webhook as the single-webhook GET returns it. The list-valued and object-valued fields stay raw
// JSON so the provider owns their decoding and a server addition never breaks a read.
type Webhook struct {
	Identifier      string
	Title           string
	Description     *string
	Icon            *string
	Enabled         *bool
	IntegrationType *string
	Mappings        json.RawMessage
	Security        json.RawMessage
	WebhookKey      *string
	URL             *string
	CreatedAt       *string
	CreatedBy       *string
	UpdatedAt       *string
	UpdatedBy       *string
}

// WebhookAPIError is a non-2xx answer of the webhook operations, with Port's message, error code and trace id. It never
// carries a request or response body, so a secret echoed by Port cannot reach a diagnostic.
type WebhookAPIError struct {
	StatusCode int
	Code       string
	Message    string
	TraceID    string
}

func (e *WebhookAPIError) Error() string {
	message := e.Message
	if message == "" {
		message = e.Code
	}
	if message == "" {
		message = fmt.Sprintf("Port API returned HTTP %d", e.StatusCode)
	}
	if e.TraceID != "" {
		message += " (trace_id=" + e.TraceID + ")"
	}
	return message
}

// Is lets callers match the shared not-found and conflict sentinels.
func (e *WebhookAPIError) Is(target error) bool {
	return (target == ErrNotFound && e.StatusCode == http.StatusNotFound) ||
		(target == ErrConflict && e.StatusCode == http.StatusConflict)
}

// WebhookAmbiguousCreateError reports a POST that failed with a server or transport error: Port may or may not have
// created the webhook. The POST is never replayed and the webhook is never adopted.
type WebhookAmbiguousCreateError struct {
	Err error
}

func (e *WebhookAmbiguousCreateError) Error() string {
	return fmt.Sprintf("creating the webhook failed (%v) and Port may have created it", e.Err)
}

func (e *WebhookAmbiguousCreateError) Unwrap() error { return e.Err }

const (
	webhookMaxAttempts = 4
	webhookTimeout     = 2 * time.Minute
)

// webhookBackoffBase is the first retry delay when Port sends no Retry-After or x-ratelimit-reset header.
var webhookBackoffBase = 250 * time.Millisecond

// CreateWebhook sends one POST and returns the identifier Port answered with, which is empty when the answer carries
// none. A POST is never replayed after a server or transport error (a 429 is retried: Port rejected it unprocessed).
func (c *Client) CreateWebhook(ctx context.Context, body map[string]any) (string, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encoding webhook: %w", err)
	}
	raw, err := c.webhookRequest(ctx, http.MethodPost, webhookCollectionPath, encoded)
	if err != nil {
		var apiErr *WebhookAPIError
		if errors.As(err, &apiErr) && apiErr.StatusCode < 500 {
			return "", err
		}
		return "", &WebhookAmbiguousCreateError{Err: err}
	}
	return webhookAnsweredIdentifier(raw)
}

// GetWebhook reads one webhook. A 404 satisfies errors.Is(err, ErrNotFound).
func (c *Client) GetWebhook(ctx context.Context, identifier string) (*Webhook, error) {
	raw, err := c.webhookRequest(ctx, http.MethodGet, webhookItemPath(identifier), nil)
	if err != nil {
		return nil, err
	}
	hook, err := webhookDecodeEnvelope(raw)
	if err != nil {
		return nil, fmt.Errorf("reading webhook %q: %w", identifier, err)
	}
	if hook == nil {
		return nil, fmt.Errorf("reading webhook %q: the answer holds no webhook object", identifier)
	}
	return hook, nil
}

// UpdateWebhook sends one PATCH with the changed top-level keys.
func (c *Client) UpdateWebhook(ctx context.Context, identifier string, body map[string]any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encoding webhook: %w", err)
	}
	raw, err := c.webhookRequest(ctx, http.MethodPatch, webhookItemPath(identifier), encoded)
	if err != nil {
		return err
	}
	return webhookCheckWriteResponse(raw)
}

// DeleteWebhook deletes one webhook. An already absent webhook is success.
func (c *Client) DeleteWebhook(ctx context.Context, identifier string) error {
	_, err := c.webhookRequest(ctx, http.MethodDelete, webhookItemPath(identifier), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

const webhookCollectionPath = "/v1/webhooks"

func webhookItemPath(identifier string) string {
	return webhookCollectionPath + "/" + url.PathEscape(identifier)
}

// webhookCheckWriteResponse accepts the empty body and any JSON object that does not say ok:false. The spec declares no
// 2xx response for the writes, and state always comes from the read that follows.
func webhookCheckWriteResponse(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var envelope struct {
		OK *bool `json:"ok"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return errors.New("unexpected webhook response body")
	}
	if envelope.OK != nil && !*envelope.OK {
		return errors.New("port answered ok:false")
	}
	return nil
}

// webhookAnsweredIdentifier returns the identifier a write answer carries, or "" when it carries none.
func webhookAnsweredIdentifier(raw []byte) (string, error) {
	if err := webhookCheckWriteResponse(raw); err != nil {
		return "", fmt.Errorf("webhook create: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	// An answer without a readable webhook leaves the identifier to the caller; state comes from the GET.
	if hook, err := webhookDecodeEnvelope(raw); err == nil && hook != nil {
		return hook.Identifier, nil
	}
	return "", nil
}

// webhookDecodeEnvelope finds the webhook object under "integration" (what Port answers), else "webhook", else at the top
// level when it has an identifier. It returns nil without error when the answer holds none.
func webhookDecodeEnvelope(raw []byte) (*Webhook, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, errors.New("unexpected response body")
	}
	if ok, present := envelope["ok"]; present && string(bytes.TrimSpace(ok)) == "false" {
		return nil, errors.New("port answered ok:false")
	}
	for _, key := range []string{"integration", "webhook"} {
		if object, present := envelope[key]; present && len(bytes.TrimSpace(object)) > 0 && string(bytes.TrimSpace(object)) != "null" {
			return webhookDecodeObject(object)
		}
	}
	if _, present := envelope["identifier"]; present {
		return webhookDecodeObject(raw)
	}
	return nil, nil
}

func webhookDecodeObject(raw json.RawMessage) (*Webhook, error) {
	var wire struct {
		Identifier      string          `json:"identifier"`
		Title           string          `json:"title"`
		Description     json.RawMessage `json:"description"`
		Icon            json.RawMessage `json:"icon"`
		Enabled         *bool           `json:"enabled"`
		IntegrationType json.RawMessage `json:"integrationType"`
		Mappings        json.RawMessage `json:"mappings"`
		Security        json.RawMessage `json:"security"`
		WebhookKey      json.RawMessage `json:"webhookKey"`
		URL             json.RawMessage `json:"url"`
		CreatedAt       json.RawMessage `json:"createdAt"`
		CreatedBy       json.RawMessage `json:"createdBy"`
		UpdatedAt       json.RawMessage `json:"updatedAt"`
		UpdatedBy       json.RawMessage `json:"updatedBy"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("the webhook object is not valid: %w", err)
	}
	return &Webhook{
		Identifier:      wire.Identifier,
		Title:           wire.Title,
		Description:     webhookString(wire.Description),
		Icon:            webhookString(wire.Icon),
		Enabled:         wire.Enabled,
		IntegrationType: webhookString(wire.IntegrationType),
		Mappings:        wire.Mappings,
		Security:        wire.Security,
		WebhookKey:      webhookString(wire.WebhookKey),
		URL:             webhookString(wire.URL),
		CreatedAt:       webhookString(wire.CreatedAt),
		CreatedBy:       webhookString(wire.CreatedBy),
		UpdatedAt:       webhookString(wire.UpdatedAt),
		UpdatedBy:       webhookString(wire.UpdatedBy),
	}, nil
}

func webhookString(raw json.RawMessage) *string {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}

// webhookRequest sends one request with its own 2 minute deadline. It retries 429 for every method, and server or
// transport errors only for methods that are safe to repeat; a POST is sent exactly once unless Port answered 429.
// No request or response body is ever logged or put into an error.
func (c *Client) webhookRequest(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, webhookTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	repeatable := method != http.MethodPost
	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	refreshed := false
	for attempt := 1; ; attempt++ {
		status, header, raw, sendErr := c.webhookSend(ctx, method, path, body, token)
		if sendErr != nil {
			if !repeatable || attempt >= webhookMaxAttempts || ctx.Err() != nil {
				return nil, sendErr
			}
			if waitErr := webhookWait(ctx, webhookRetryDelay(nil, attempt, time.Now()), deadline); waitErr != nil {
				return nil, sendErr
			}
			continue
		}
		if status >= 200 && status < 300 {
			return raw, nil
		}
		apiErr := webhookAPIError(status, header, raw)
		if status == http.StatusUnauthorized && c.staticToken == "" && !refreshed {
			c.tokenMu.Lock()
			if c.accessToken == token {
				c.accessToken = ""
				c.tokenExpiry = time.Time{}
			}
			c.tokenMu.Unlock()
			if token, err = c.bearerToken(ctx); err != nil {
				return nil, err
			}
			refreshed = true
			attempt--
			continue
		}
		retry := status == http.StatusTooManyRequests || (repeatable && status >= 500)
		if !retry || attempt >= webhookMaxAttempts {
			return nil, apiErr
		}
		if waitErr := webhookWait(ctx, webhookRetryDelay(header, attempt, time.Now()), deadline); waitErr != nil {
			return nil, apiErr
		}
	}
}

func (c *Client) webhookSend(ctx context.Context, method, path string, body []byte, token string) (int, http.Header, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("creating webhook request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("calling Port webhook API: %w", err)
	}
	raw, readErr := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if readErr != nil {
		return 0, nil, nil, fmt.Errorf("reading webhook response: %w", readErr)
	}
	if closeErr != nil {
		return 0, nil, nil, fmt.Errorf("closing webhook response: %w", closeErr)
	}
	return resp.StatusCode, resp.Header, raw, nil
}

func webhookAPIError(status int, header http.Header, raw []byte) *WebhookAPIError {
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &body)
	return &WebhookAPIError{
		StatusCode: status,
		Code:       body.Error,
		Message:    body.Message,
		TraceID:    header.Get("X-Trace-Id"),
	}
}

// webhookRetryDelay is the wait before the next attempt: Retry-After (seconds or HTTP date) or x-ratelimit-reset
// (seconds) when Port sends one, otherwise exponential backoff.
func webhookRetryDelay(header http.Header, attempt int, now time.Time) time.Duration {
	if header != nil {
		if value := strings.TrimSpace(header.Get("Retry-After")); value != "" {
			if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
				return time.Duration(seconds * float64(time.Second))
			}
			if when, err := http.ParseTime(value); err == nil {
				if wait := when.Sub(now); wait > 0 {
					return wait
				}
				return 0
			}
		}
		if value := strings.TrimSpace(header.Get("X-RateLimit-Reset")); value != "" {
			if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
				return time.Duration(seconds * float64(time.Second))
			}
		}
	}
	return webhookBackoffBase << (attempt - 1)
}

// webhookWait sleeps for delay. It refuses to wait past the request deadline, so the caller returns the error it has.
func webhookWait(ctx context.Context, delay time.Duration, deadline time.Time) error {
	if delay > time.Until(deadline) {
		return context.DeadlineExceeded
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
