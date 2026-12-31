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
	organizationSecretsPath = "/v1/organization/secrets"

	// organizationSecretMaxAttempts bounds every retried request (429 for all methods, 5xx and transport errors for
	// idempotent methods only).
	organizationSecretMaxAttempts = 5
	organizationSecretMaxWait     = 60 * time.Second
)

// organizationSecretBackoffBase is the first exponential wait; unit tests shorten it.
var organizationSecretBackoffBase = time.Second

// OrganizationSecret is the metadata Port returns for an organization secret. The value is never returned.
type OrganizationSecret struct {
	SecretName  string  `json:"secretName"`
	Description *string `json:"description"`
	CreatedAt   *string `json:"createdAt"`
	UpdatedAt   *string `json:"updatedAt"`
}

// OrganizationSecretCreateRequest is the POST body. Description is sent only when set.
type OrganizationSecretCreateRequest struct {
	SecretName  string  `json:"secretName"`
	SecretValue string  `json:"secretValue"`
	Description *string `json:"description,omitempty"`
}

// OrganizationSecretUpdateRequest is the PATCH body. A nil field is not sent; a pointer to "" is sent as "".
type OrganizationSecretUpdateRequest struct {
	SecretValue *string `json:"secretValue,omitempty"`
	Description *string `json:"description,omitempty"`
}

// IsEmpty reports whether the request would send no field.
func (r OrganizationSecretUpdateRequest) IsEmpty() bool {
	return r.SecretValue == nil && r.Description == nil
}

// OrganizationSecretAPIError is a non-2xx answer of the organization secret endpoints. It never carries a request body.
type OrganizationSecretAPIError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
	TraceID    string
	cause      error
}

func (e *OrganizationSecretAPIError) Error() string {
	msg := fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
	if e.TraceID != "" {
		msg += " (trace_id=" + e.TraceID + ")"
	}
	return msg
}

// Unwrap exposes ErrNotFound for 404 and ErrConflict for 409.
func (e *OrganizationSecretAPIError) Unwrap() error { return e.cause }

func organizationSecretPath(name string) string {
	return organizationSecretsPath + "/" + url.PathEscape(name)
}

func organizationSecretIdempotent(method string) bool {
	return method == http.MethodGet || method == http.MethodDelete
}

func organizationSecretWait(attempt int, header http.Header) time.Duration {
	for _, key := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		if secs, err := strconv.ParseFloat(strings.TrimSpace(header.Get(key)), 64); err == nil && secs >= 0 {
			return min(time.Duration(secs*float64(time.Second)), organizationSecretMaxWait)
		}
	}
	return min(organizationSecretBackoffBase<<(attempt-1), organizationSecretMaxWait)
}

func organizationSecretSleep(ctx context.Context, d time.Duration) error {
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

// organizationSecretRequest sends one logical request. It retries 429 for every method (the request was refused),
// re-authenticates once on 401, and retries 5xx and transport errors only for idempotent methods: a write that may
// have been applied is never replayed.
func (c *Client) organizationSecretRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding organization secret request: %w", err)
		}
		payload = encoded
	}

	idempotent := organizationSecretIdempotent(method)
	reauthenticated := false
	for attempt := 1; ; attempt++ {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reqBody io.Reader
		if payload != nil {
			reqBody = bytes.NewReader(payload)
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
			if idempotent && attempt < organizationSecretMaxAttempts && ctx.Err() == nil {
				if sleepErr := organizationSecretSleep(ctx, organizationSecretWait(attempt, nil)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		status := resp.StatusCode

		if status >= 200 && status < 300 {
			return raw, nil
		}

		if status == http.StatusUnauthorized && c.staticToken == "" && !reauthenticated {
			reauthenticated = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			attempt--
			continue
		}
		if attempt < organizationSecretMaxAttempts {
			if status == http.StatusTooManyRequests || (status >= 500 && idempotent) {
				if sleepErr := organizationSecretSleep(ctx, organizationSecretWait(attempt, resp.Header)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
		}
		return nil, organizationSecretAPIError(method, path, status, raw, resp.Header.Get("X-Trace-Id"))
	}
}

func organizationSecretAPIError(method, path string, status int, raw []byte, traceID string) error {
	var envelope struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &envelope)
	msg := strings.TrimSpace(envelope.Message)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", status)
	}
	apiErr := &OrganizationSecretAPIError{Method: method, Path: path, StatusCode: status, Message: msg, TraceID: traceID}
	switch status {
	case http.StatusNotFound:
		apiErr.cause = ErrNotFound
	case http.StatusConflict:
		apiErr.cause = ErrConflict
	}
	return apiErr
}

// CreateOrganizationSecret creates a secret with one POST. Port declares no 2xx body for it, so none is read; call
// GetOrganizationSecret for the stored metadata. It is never replayed after a 5xx or a transport error.
func (c *Client) CreateOrganizationSecret(ctx context.Context, req OrganizationSecretCreateRequest) error {
	_, err := c.organizationSecretRequest(ctx, http.MethodPost, organizationSecretsPath, req)
	return err
}

// GetOrganizationSecret reads the metadata of a secret; a missing secret wraps ErrNotFound.
func (c *Client) GetOrganizationSecret(ctx context.Context, name string) (*OrganizationSecret, error) {
	raw, err := c.organizationSecretRequest(ctx, http.MethodGet, organizationSecretPath(name), nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Secret *OrganizationSecret `json:"secret"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding organization secret response: %w", err)
	}
	if envelope.Secret == nil {
		return nil, errors.New("organization secret response has no secret object")
	}
	return envelope.Secret, nil
}

// UpdateOrganizationSecret patches only the fields set in req. Port declares no 2xx body for it, so none is read.
func (c *Client) UpdateOrganizationSecret(ctx context.Context, name string, req OrganizationSecretUpdateRequest) error {
	_, err := c.organizationSecretRequest(ctx, http.MethodPatch, organizationSecretPath(name), req)
	return err
}

// DeleteOrganizationSecret deletes a secret; a missing secret is success.
func (c *Client) DeleteOrganizationSecret(ctx context.Context, name string) error {
	_, err := c.organizationSecretRequest(ctx, http.MethodDelete, organizationSecretPath(name), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
