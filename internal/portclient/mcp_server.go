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

// mcpServerBlueprint is the protected system blueprint that holds MCP connectors. The resource only ever
// reads and writes entities of this blueprint; it never touches the blueprint itself.
const mcpServerBlueprint = "_mcp_server"

// mcpServerMaxAttempts bounds how often one request is sent when Port answers 429.
const mcpServerMaxAttempts = 5

// Delays between 429 retries. Variables so unit tests can shorten them.
var (
	mcpServerRetryBase = time.Second
	mcpServerRetryCap  = 30 * time.Second
)

// MCPServerTeams decodes the team field of an entity, which Port returns as a string, an array or null.
type MCPServerTeams []string

// UnmarshalJSON accepts a string, an array of strings or null.
func (t *MCPServerTeams) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*t = nil
		return nil
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err == nil {
		if single == "" {
			*t = nil
			return nil
		}
		*t = MCPServerTeams{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(trimmed, &many); err != nil {
		return fmt.Errorf("team must be a string or an array of strings: %w", err)
	}
	if len(many) == 0 {
		*t = nil
		return nil
	}
	*t = MCPServerTeams(many)
	return nil
}

// MCPServerOAuthConfig is the oauth_config property of an MCP server entity.
type MCPServerOAuthConfig struct {
	ClientID     *string `json:"client_id,omitempty"`
	ClientSecret *string `json:"client_secret,omitempty"`
	Scope        *string `json:"scope,omitempty"`
	GrantType    *string `json:"grant_type,omitempty"`
}

// MCPServerProperties are the blueprint properties of an MCP server entity.
type MCPServerProperties struct {
	URL          string                `json:"url"`
	Description  *string               `json:"description,omitempty"`
	AllowedTools []string              `json:"allowed_tools,omitempty"`
	Exposed      *bool                 `json:"exposed,omitempty"`
	Headers      map[string]string     `json:"headers,omitempty"`
	OAuthConfig  *MCPServerOAuthConfig `json:"oauth_config,omitempty"`
}

// MCPServerEntity is an entity of the _mcp_server blueprint as Port returns it.
type MCPServerEntity struct {
	Identifier string              `json:"identifier"`
	Title      string              `json:"title,omitempty"`
	Icon       string              `json:"icon,omitempty"`
	Team       MCPServerTeams      `json:"team,omitempty"`
	Properties MCPServerProperties `json:"properties"`
	CreatedAt  string              `json:"createdAt,omitempty"`
	UpdatedAt  string              `json:"updatedAt,omitempty"`
	CreatedBy  string              `json:"createdBy,omitempty"`
	UpdatedBy  string              `json:"updatedBy,omitempty"`
}

type mcpServerEnvelope struct {
	OK     bool             `json:"ok"`
	Entity *MCPServerEntity `json:"entity"`
}

// MCPServerAPIError is a non-2xx answer of the Port API for an MCP server request.
type MCPServerAPIError struct {
	StatusCode int
	Message    string
	TraceID    string
	cause      error
}

// Error describes the status, Port's message and the trace id.
func (e *MCPServerAPIError) Error() string {
	msg := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, e.Message)
	if e.TraceID != "" {
		msg += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return msg
}

// Unwrap exposes ErrNotFound for 404 and ErrConflict for 409.
func (e *MCPServerAPIError) Unwrap() error { return e.cause }

func newMCPServerAPIError(status int, header http.Header, raw []byte) *MCPServerAPIError {
	var payload struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &payload)
	message := payload.Message
	if message == "" {
		message = payload.Error
	}
	if message == "" {
		message = http.StatusText(status)
	}
	apiErr := &MCPServerAPIError{StatusCode: status, Message: message, TraceID: header.Get("X-Trace-Id")}
	switch status {
	case http.StatusNotFound:
		apiErr.cause = ErrNotFound
	case http.StatusConflict:
		apiErr.cause = ErrConflict
	}
	return apiErr
}

func mcpServerEntityPath(identifier string) string {
	return "/v1/blueprints/" + mcpServerBlueprint + "/entities/" + url.PathEscape(identifier)
}

// CreateMCPServer creates one MCP server entity. It never upserts: an existing identifier is an error.
func (c *Client) CreateMCPServer(ctx context.Context, body map[string]any) (*MCPServerEntity, error) {
	query := url.Values{}
	query.Set("upsert", "false")
	raw, err := c.doMCPServer(ctx, http.MethodPost, "/v1/blueprints/"+mcpServerBlueprint+"/entities", query, body)
	if err != nil {
		return nil, err
	}
	return decodeMCPServer(raw)
}

// GetMCPServer reads one MCP server entity. A missing entity is ErrNotFound.
func (c *Client) GetMCPServer(ctx context.Context, identifier string) (*MCPServerEntity, error) {
	raw, err := c.doMCPServer(ctx, http.MethodGet, mcpServerEntityPath(identifier), nil, nil)
	if err != nil {
		return nil, err
	}
	return decodeMCPServer(raw)
}

// PatchMCPServer sends a sparse update: only the fields in body change.
func (c *Client) PatchMCPServer(ctx context.Context, identifier string, body map[string]any) (*MCPServerEntity, error) {
	raw, err := c.doMCPServer(ctx, http.MethodPatch, mcpServerEntityPath(identifier), nil, body)
	if err != nil {
		return nil, err
	}
	return decodeMCPServer(raw)
}

// DeleteMCPServer deletes one MCP server entity and never cascades to dependents.
func (c *Client) DeleteMCPServer(ctx context.Context, identifier string) error {
	query := url.Values{}
	query.Set("delete_dependents", "false")
	_, err := c.doMCPServer(ctx, http.MethodDelete, mcpServerEntityPath(identifier), query, nil)
	return err
}

func decodeMCPServer(raw []byte) (*MCPServerEntity, error) {
	var env mcpServerEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decoding MCP server response: %w", err)
	}
	if env.Entity == nil {
		return nil, errors.New("decoding MCP server response: the response has no entity")
	}
	return env.Entity, nil
}

// doMCPServer sends one request to the entity API. It refreshes the token once on 401 and retries 429 with
// backoff for every method (Retry-After or x-ratelimit-reset when present, exponential otherwise).
func (c *Client) doMCPServer(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		payload = encoded
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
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
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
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
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("reading Port API response: %w", readErr)
		}

		if resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" && !refreshed {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < mcpServerMaxAttempts {
			if err := mcpServerSleep(ctx, mcpServerRetryDelay(resp.Header, attempt)); err != nil {
				return nil, err
			}
			attempt++
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, newMCPServerAPIError(resp.StatusCode, resp.Header, raw)
		}
		return raw, nil
	}
}

// mcpServerRetryDelay is how long to wait before the next try of a 429 answer.
func mcpServerRetryDelay(header http.Header, attempt int) time.Duration {
	wait := mcpServerRetryBase << (attempt - 1)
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
	if wait > mcpServerRetryCap {
		wait = mcpServerRetryCap
	}
	return wait
}

func mcpServerSleep(ctx context.Context, d time.Duration) error {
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
