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
	"regexp"
	"strconv"
	"strings"
	"time"
)

// serviceAccountBlueprint is the built-in blueprint that holds users, and with them service accounts. The
// resource only ever reads and writes entities of this blueprint; it never touches the blueprint itself and
// never calls the users, apps or rotate-credentials endpoints.
const serviceAccountBlueprint = "_user"

// serviceAccountMaxAttempts bounds how often one request is sent when Port answers 429.
const serviceAccountMaxAttempts = 5

// Delays between 429 retries. Variables so unit tests can shorten them.
var (
	serviceAccountRetryBase = time.Second
	serviceAccountRetryCap  = 30 * time.Second
)

// ServiceAccountPortType is the value of the port_type property that marks a user entity as a service account.
const ServiceAccountPortType = "Service Account"

// ServiceAccountProperties are the properties of a _user entity that the resource reads. Properties outside
// this set (teams' mirrors, extension properties) are not decoded and never reach state.
type ServiceAccountProperties struct {
	PortType string `json:"port_type"`
	PortRole string `json:"port_role"`
	Status   string `json:"status"`
	// ModeratedBlueprints are the blueprints a Moderator moderates. Port returns null, [] or absent for none.
	ModeratedBlueprints []string `json:"moderated_blueprints"`
}

// ServiceAccountEntity is a _user entity as Port returns it, reduced to the keys the resource owns.
type ServiceAccountEntity struct {
	Identifier string                   `json:"identifier"`
	Title      string                   `json:"title"`
	Properties ServiceAccountProperties `json:"properties"`
}

// serviceAccountEnvelope is the shape the get and patch responses are decoded into. It has no field for
// additionalData, so credentials are never decoded from them.
type serviceAccountEnvelope struct {
	Entity *ServiceAccountEntity `json:"entity"`
}

// serviceAccountCreateEnvelope is the shape the plain create response is decoded into. Of the one-time
// credentials it has the client ID only, which is not a secret. It has no field for the client secret, so the
// secret is never decoded.
type serviceAccountCreateEnvelope struct {
	Entity         *ServiceAccountEntity `json:"entity"`
	AdditionalData struct {
		Credentials struct {
			ClientID string `json:"clientId"`
		} `json:"credentials"`
	} `json:"additionalData"`
}

// ServiceAccountError is a non-2xx answer of the Port API. Message is empty for the organization-secret and
// access-token requests, because Port may echo request input, which holds a credential there.
type ServiceAccountError struct {
	Status  int
	Code    string
	Message string
	TraceID string
	cause   error
}

// Error describes the status, the code, Port's message when it is kept, and the trace id.
func (e *ServiceAccountError) Error() string {
	msg := fmt.Sprintf("Port API returned HTTP %d", e.Status)
	if e.Message != "" {
		msg += ": " + e.Message
	} else if e.Code != "" {
		msg += " (" + e.Code + ")"
	}
	if e.TraceID != "" {
		msg += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return msg
}

// Unwrap exposes ErrNotFound for 404 and ErrConflict for 409.
func (e *ServiceAccountError) Unwrap() error { return e.cause }

var serviceAccountTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,100}$`)

// newServiceAccountError builds the typed error from Port's envelope and never from the raw body. A code or
// trace id that is not a short token is dropped.
func newServiceAccountError(status int, header http.Header, raw []byte, keepMessage bool) *ServiceAccountError {
	var payload struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &payload)
	apiErr := &ServiceAccountError{Status: status}
	if serviceAccountTokenPattern.MatchString(payload.Error) {
		apiErr.Code = payload.Error
	}
	if trace := header.Get("X-Trace-Id"); serviceAccountTokenPattern.MatchString(trace) {
		apiErr.TraceID = trace
	}
	if keepMessage {
		apiErr.Message = payload.Message
		if apiErr.Message == "" {
			apiErr.Message = http.StatusText(status)
		}
	}
	switch status {
	case http.StatusNotFound:
		apiErr.cause = ErrNotFound
	case http.StatusConflict:
		apiErr.cause = ErrConflict
	}
	return apiErr
}

func serviceAccountEntityPath(identifier string) string {
	return "/v1/blueprints/" + serviceAccountBlueprint + "/entities/" + url.PathEscape(identifier)
}

// CreateServiceAccount creates one service account entity. It never upserts: an existing identifier is an
// error. The create response also carries the account's one-time credentials; this function decodes only the
// entity and drops the rest, so the credentials are discarded.
func (c *Client) CreateServiceAccount(ctx context.Context, body map[string]any) (*ServiceAccountEntity, error) {
	entity, _, err := c.CreateServiceAccountWithClientID(ctx, body)
	return entity, err
}

// CreateServiceAccountWithClientID creates one service account entity like CreateServiceAccount and also returns
// the client ID of the service account from the create response (the client ID is not a secret).
// The client ID is empty when Port returned no credentials. The client secret is never decoded.
func (c *Client) CreateServiceAccountWithClientID(ctx context.Context, body map[string]any) (*ServiceAccountEntity, string, error) {
	raw, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodPost, path: "/v1/blueprints/" + serviceAccountBlueprint + "/entities",
		query: url.Values{"upsert": {"false"}}, body: body, keepMessage: true,
	})
	if err != nil {
		return nil, "", err
	}
	var env serviceAccountCreateEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, "", errors.New("decoding service account response: the response is not valid JSON of the expected shape")
	}
	if env.Entity == nil {
		return nil, "", errors.New("decoding service account response: the response has no entity")
	}
	return env.Entity, env.AdditionalData.Credentials.ClientID, nil
}

// GetServiceAccount reads one service account entity. A missing entity is ErrNotFound.
func (c *Client) GetServiceAccount(ctx context.Context, identifier string) (*ServiceAccountEntity, error) {
	raw, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodGet, path: serviceAccountEntityPath(identifier), keepMessage: true,
	})
	if err != nil {
		return nil, err
	}
	return decodeServiceAccount(raw)
}

// PatchServiceAccount sends a sparse update: only the keys in body change.
func (c *Client) PatchServiceAccount(ctx context.Context, identifier string, body map[string]any) (*ServiceAccountEntity, error) {
	raw, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodPatch, path: serviceAccountEntityPath(identifier), body: body, keepMessage: true,
	})
	if err != nil {
		return nil, err
	}
	return decodeServiceAccount(raw)
}

// DisableServiceAccount sets status to Disabled and sends nothing else. A disabled service account can no
// longer get tokens or use existing ones.
func (c *Client) DisableServiceAccount(ctx context.Context, identifier string) error {
	_, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodPatch, path: serviceAccountEntityPath(identifier),
		body:        map[string]any{"properties": map[string]any{"status": "Disabled"}},
		keepMessage: true,
	})
	return err
}

// DeleteServiceAccount deletes one service account entity and never cascades to dependents.
func (c *Client) DeleteServiceAccount(ctx context.Context, identifier string) error {
	_, err := c.doServiceAccount(ctx, serviceAccountRequest{
		method: http.MethodDelete, path: serviceAccountEntityPath(identifier),
		query: url.Values{"delete_dependents": {"false"}}, keepMessage: true,
	})
	return err
}

func decodeServiceAccount(raw []byte) (*ServiceAccountEntity, error) {
	var env serviceAccountEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, errors.New("decoding service account response: the response is not valid JSON of the expected shape")
	}
	if env.Entity == nil {
		return nil, errors.New("decoding service account response: the response has no entity")
	}
	return env.Entity, nil
}

type serviceAccountRequest struct {
	method string
	path   string
	query  url.Values
	body   any
	// keepMessage keeps Port's message in the typed error. It is false for requests whose input holds a credential.
	keepMessage bool
}

// doServiceAccount sends one request. It refreshes the token once on 401 and retries 429 with backoff for
// every method (Retry-After or x-ratelimit-reset when present, exponential otherwise). It never re-sends a
// request after a 5xx or a transport error, because a POST is not replay-safe.
func (c *Client) doServiceAccount(ctx context.Context, sr serviceAccountRequest) ([]byte, error) {
	var payload []byte
	if sr.body != nil {
		encoded, err := json.Marshal(sr.body)
		if err != nil {
			return nil, errors.New("encoding request body failed")
		}
		payload = encoded
	}
	target := c.baseURL + sr.path
	if len(sr.query) > 0 {
		target += "?" + sr.query.Encode()
	}

	refreshed := false
	attempt := 1
	for {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if payload != nil {
			reader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, sr.method, target, reader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("calling Port API: %w", scrubTransportError(err))
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, errors.New("reading Port API response failed")
		}

		if resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" && !refreshed {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < serviceAccountMaxAttempts {
			if err := serviceAccountSleep(ctx, serviceAccountRetryDelay(resp.Header, attempt)); err != nil {
				return nil, err
			}
			attempt++
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, newServiceAccountError(resp.StatusCode, resp.Header, raw, sr.keepMessage)
		}
		return raw, nil
	}
}

// scrubTransportError returns the cause of a transport failure without the request URL or body.
func scrubTransportError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// serviceAccountRetryDelay is how long to wait before the next try of a 429 answer.
func serviceAccountRetryDelay(header http.Header, attempt int) time.Duration {
	wait := serviceAccountRetryBase << (attempt - 1)
	if v := strings.TrimSpace(header.Get("Retry-After")); v != "" {
		if seconds, err := strconv.Atoi(v); err == nil && seconds >= 0 {
			wait = time.Duration(seconds) * time.Second
		} else if at, err := http.ParseTime(v); err == nil {
			wait = time.Until(at)
		}
	} else if v := strings.TrimSpace(header.Get("X-Ratelimit-Reset")); v != "" {
		if seconds, err := strconv.Atoi(v); err == nil && seconds >= 0 {
			wait = time.Duration(seconds) * time.Second
		}
	}
	if wait < 0 {
		wait = 0
	}
	if wait > serviceAccountRetryCap {
		wait = serviceAccountRetryCap
	}
	return wait
}

func serviceAccountSleep(ctx context.Context, d time.Duration) error {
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
