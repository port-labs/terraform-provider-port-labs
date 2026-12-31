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

// IntegrationAPIError is a non-2xx answer of the integration routes. A 404 matches ErrNotFound and a 409
// matches ErrConflict. DetailsPath is the optional details.path of a 422 body (the pointer to the offending field).
type IntegrationAPIError struct {
	StatusCode  int
	Code        string
	Message     string
	DetailsPath string
	TraceID     string
}

func (e *IntegrationAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = "no message"
	}
	out := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, msg)
	if e.TraceID != "" {
		out += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return out
}

// Is lets errors.Is(err, ErrNotFound) and errors.Is(err, ErrConflict) match the status of the answer.
func (e *IntegrationAPIError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrConflict:
		return e.StatusCode == http.StatusConflict
	}
	return false
}

// ErrIntegrationResponse marks a success answer that cannot be used (not JSON, no integration, another id).
var ErrIntegrationResponse = errors.New("unexpected response from Port")

// IntegrationChangelogDestination is the changelogDestination object of an integration.
type IntegrationChangelogDestination struct {
	Type  *string
	URL   *string
	Agent *bool
}

// Empty reports whether no field of the destination is set (Port answers {} for no destination).
func (d *IntegrationChangelogDestination) Empty() bool {
	return d == nil || (d.Type == nil && d.URL == nil && d.Agent == nil)
}

// Integration is the decoded integration of a GET. Absent and null fields are nil. Spec and Config are nil when
// absent or null and hold json.Number for numbers, so that a number is returned exactly as Port wrote it.
type Integration struct {
	InstallationID       string
	InstallationAppType  *string
	InstallationType     *string
	Title                *string
	Version              *string
	PinnedVersion        *string
	Spec                 map[string]any
	Config               map[string]any
	ChangelogDestination *IntegrationChangelogDestination
	// Status is statusInfo.integrationStatus.status, StatusMessage its message.
	Status        *string
	StatusMessage *string
}

// IntegrationSpecValidation is the outcome of a spec validation that Port answered.
type IntegrationSpecValidation struct {
	Valid   bool
	Message string
	TraceID string
}

// Timing of the integration request function. Variables so that tests can shorten them.
var (
	integrationRetrySleep = func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	integrationRetryBaseDelay = time.Second
	integrationRetryMaxDelay  = 30 * time.Second
	integrationRetryMaxWait   = time.Minute
)

const (
	integrationMaxRateLimitedAttempts = 6
	integrationMaxServerAttempts      = 3
)

type integrationResponse struct {
	StatusCode int
	Body       []byte
	TraceID    string
}

// integrationIdempotent reports whether a request can be sent again after a 5xx or a transport error: a read, a
// sparse PATCH that sets absolute values, and a DELETE that treats 404 as done. A POST is never sent again.
func integrationIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// integrationRateLimitWait is how long to wait before sending a request again after a 429.
func integrationRateLimitWait(h http.Header, attempt int) time.Duration {
	var wait time.Duration
	if secs, err := strconv.ParseFloat(strings.TrimSpace(h.Get("Retry-After")), 64); err == nil && secs >= 0 {
		wait = time.Duration(secs * float64(time.Second))
	} else if secs, err := strconv.ParseFloat(strings.TrimSpace(h.Get("x-ratelimit-reset")), 64); err == nil && secs >= 0 {
		wait = time.Duration(secs * float64(time.Second))
	} else {
		wait = integrationRetryBaseDelay
		for i := 1; i < attempt && wait < integrationRetryMaxDelay; i++ {
			wait *= 2
		}
		if wait > integrationRetryMaxDelay {
			wait = integrationRetryMaxDelay
		}
	}
	if wait > integrationRetryMaxWait {
		wait = integrationRetryMaxWait
	}
	return wait
}

func integrationServerWait(attempt int) time.Duration {
	wait := integrationRetryBaseDelay
	for i := 1; i < attempt && wait < integrationRetryMaxDelay; i++ {
		wait *= 2
	}
	if wait > integrationRetryMaxDelay {
		wait = integrationRetryMaxDelay
	}
	return wait
}

func integrationAPIError(status int, raw []byte, traceID string) *IntegrationAPIError {
	apiErr := &IntegrationAPIError{StatusCode: status, TraceID: traceID}
	var body struct {
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(raw, &body) == nil {
		apiErr.Code = body.Error
		apiErr.Message = body.Message
		var details struct {
			Path string `json:"path"`
		}
		if len(body.Details) > 0 && json.Unmarshal(body.Details, &details) == nil {
			apiErr.DetailsPath = details.Path
		}
	}
	if apiErr.Message == "" && apiErr.Code == "" {
		apiErr.Message = fmt.Sprintf("Port API returned HTTP %d", status)
	}
	return apiErr
}

// integrationRequest sends one request to an integration route and returns the status, body and trace id of a 2xx
// answer. Every other status is an *IntegrationAPIError. A 429 is sent again on every method after the wait Port asks
// for (Retry-After, else x-ratelimit-reset, else an exponential backoff). A 5xx or a transport error is sent again
// only for an idempotent method. A 401 with client credentials refreshes the token once.
func (c *Client) integrationRequest(ctx context.Context, method, path string, query url.Values, body any) (*integrationResponse, error) {
	var encoded []byte
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	rateLimited, serverErrors := 0, 0
	refreshed := false
	idempotent := integrationIdempotent(method)
	for {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if encoded != nil {
			reader = bytes.NewReader(encoded)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			serverErrors++
			if idempotent && serverErrors < integrationMaxServerAttempts && ctx.Err() == nil {
				if waitErr := integrationRetrySleep(ctx, integrationServerWait(serverErrors)); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		traceID := resp.Header.Get("X-Trace-Id")
		if readErr != nil {
			return nil, fmt.Errorf("reading Port API response: %w", readErr)
		}

		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			rateLimited++
			if rateLimited >= integrationMaxRateLimitedAttempts {
				return nil, integrationAPIError(resp.StatusCode, raw, traceID)
			}
			if waitErr := integrationRetrySleep(ctx, integrationRateLimitWait(resp.Header, rateLimited)); waitErr != nil {
				return nil, waitErr
			}
			continue
		case resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" && !refreshed:
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		case resp.StatusCode >= 500 && idempotent:
			serverErrors++
			if serverErrors < integrationMaxServerAttempts {
				if waitErr := integrationRetrySleep(ctx, integrationServerWait(serverErrors)); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, integrationAPIError(resp.StatusCode, raw, traceID)
		}
		return &integrationResponse{StatusCode: resp.StatusCode, Body: raw, TraceID: traceID}, nil
	}
}

func integrationPath(identifier string) string {
	return "/v1/integration/" + url.PathEscape(identifier)
}

type integrationWire struct {
	InstallationID       *string         `json:"installationId"`
	InstallationAppType  *string         `json:"installationAppType"`
	InstallationType     *string         `json:"installationType"`
	Title                *string         `json:"title"`
	Version              *string         `json:"version"`
	PinnedVersion        *string         `json:"pinnedVersion"`
	Spec                 json.RawMessage `json:"spec"`
	Config               json.RawMessage `json:"config"`
	ChangelogDestination *struct {
		Type  *string `json:"type"`
		URL   *string `json:"url"`
		Agent *bool   `json:"agent"`
	} `json:"changelogDestination"`
	StatusInfo *struct {
		IntegrationStatus *struct {
			Status  *string `json:"status"`
			Message *string `json:"message"`
		} `json:"integrationStatus"`
	} `json:"statusInfo"`
}

// integrationDocument decodes a spec or config document: nil for absent and null, an error for anything but an object.
func integrationDocument(raw json.RawMessage) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

// decodeIntegration decodes the success body of a GET: {"ok": true, "integration": {...}}. Unknown fields are
// ignored. A body that is not JSON, has no integration or names another installation is an error.
func decodeIntegration(raw []byte, identifier string) (*Integration, error) {
	var envelope struct {
		Integration json.RawMessage `json:"integration"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%w: the body is not JSON (looking up integration %q)", ErrIntegrationResponse, identifier)
	}
	trimmed := bytes.TrimSpace(envelope.Integration)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("%w: no integration in the answer for %q", ErrIntegrationResponse, identifier)
	}
	var wire integrationWire
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return nil, fmt.Errorf("%w: cannot decode the integration %q: %w", ErrIntegrationResponse, identifier, err)
	}
	if wire.InstallationID == nil || *wire.InstallationID != identifier {
		got := ""
		if wire.InstallationID != nil {
			got = *wire.InstallationID
		}
		return nil, fmt.Errorf("%w: asked for integration %q, Port answered for %q", ErrIntegrationResponse, identifier, got)
	}
	out := &Integration{
		InstallationID:      *wire.InstallationID,
		InstallationAppType: wire.InstallationAppType,
		InstallationType:    wire.InstallationType,
		Title:               wire.Title,
		Version:             wire.Version,
		PinnedVersion:       wire.PinnedVersion,
	}
	var err error
	if out.Spec, err = integrationDocument(wire.Spec); err != nil {
		return nil, fmt.Errorf("%w: spec of integration %q is not a JSON object", ErrIntegrationResponse, identifier)
	}
	if out.Config, err = integrationDocument(wire.Config); err != nil {
		return nil, fmt.Errorf("%w: config of integration %q is not a JSON object", ErrIntegrationResponse, identifier)
	}
	if wire.ChangelogDestination != nil {
		out.ChangelogDestination = &IntegrationChangelogDestination{
			Type: wire.ChangelogDestination.Type, URL: wire.ChangelogDestination.URL, Agent: wire.ChangelogDestination.Agent,
		}
	}
	if wire.StatusInfo != nil && wire.StatusInfo.IntegrationStatus != nil {
		out.Status = wire.StatusInfo.IntegrationStatus.Status
		out.StatusMessage = wire.StatusInfo.IntegrationStatus.Message
	}
	return out, nil
}

// GetIntegration reads one integration by installation id. A 404 matches ErrNotFound. The route looks up by
// installationId unless byField says otherwise, so no query is sent (the form Port accepts).
func (c *Client) GetIntegration(ctx context.Context, identifier string) (*Integration, error) {
	resp, err := c.integrationRequest(ctx, http.MethodGet, integrationPath(identifier), nil, nil)
	if err != nil {
		return nil, err
	}
	return decodeIntegration(resp.Body, identifier)
}

// CreateIntegration sends one POST /v1/integration?upsert=false and returns the status Port answered: 201 for a
// self-hosted integration, 202 for a Port-hosted one that is not up yet, 200 otherwise. The body of the answer is not
// used: the caller reads the integration back. The POST is never sent again after a 5xx or a transport error.
func (c *Client) CreateIntegration(ctx context.Context, body map[string]any) (int, error) {
	resp, err := c.integrationRequest(ctx, http.MethodPost, "/v1/integration", url.Values{"upsert": {"false"}}, body)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}

// PatchIntegration sends one sparse PATCH and returns the status: 202 for a Port-hosted spec update that is still
// being applied, 200 otherwise. The caller never sends an empty body (an empty PATCH makes Port resync).
func (c *Client) PatchIntegration(ctx context.Context, identifier string, body map[string]any) (int, error) {
	resp, err := c.integrationRequest(ctx, http.MethodPatch, integrationPath(identifier), nil, body)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}

// DeleteIntegration deletes an integration and returns the status: 202 for a Port-hosted integration that is being
// removed, 200 for a self-hosted one. A 404 matches ErrNotFound.
func (c *Client) DeleteIntegration(ctx context.Context, identifier string) (int, error) {
	resp, err := c.integrationRequest(ctx, http.MethodDelete, integrationPath(identifier), nil, nil)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}

// ValidateIntegrationSpec asks Port to validate a SaaS integration spec of the given app type. A 200 with ok true is
// valid, a 200 with ok false or a 400 is an invalid spec with Port's message, and every other answer is an error
// (the caller decides whether it matters). The POST is sent once.
func (c *Client) ValidateIntegrationSpec(ctx context.Context, appType string, body map[string]any) (*IntegrationSpecValidation, error) {
	path := "/v1/integration/" + url.PathEscape(appType) + "/spec/validate"
	resp, err := c.integrationRequest(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		var apiErr *IntegrationAPIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest {
			return &IntegrationSpecValidation{Valid: false, Message: apiErr.Message, TraceID: apiErr.TraceID}, nil
		}
		return nil, err
	}
	var answer struct {
		OK      *bool  `json:"ok"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(resp.Body, &answer); err != nil || answer.OK == nil {
		return nil, fmt.Errorf("%w: the spec validation answer has no ok field", ErrIntegrationResponse)
	}
	message := answer.Message
	if message == "" {
		message = answer.Error
	}
	return &IntegrationSpecValidation{Valid: *answer.OK, Message: message, TraceID: resp.TraceID}, nil
}
