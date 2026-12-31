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

// aiSkillBlueprint is the protected system blueprint that holds AI skills. The resource only ever reads and
// writes entities of this blueprint; it never touches the blueprint itself.
const aiSkillBlueprint = "_ai_skill"

// aiSkillMaxAttempts bounds how often one request is sent when Port answers 429.
const aiSkillMaxAttempts = 5

// Delays between 429 retries. Variables so unit tests can shorten them.
var (
	aiSkillRetryBase = time.Second
	aiSkillRetryCap  = 30 * time.Second
)

// AISkillTeams decodes the team field of an entity, which Port returns as a string, an array or null.
type AISkillTeams []string

// UnmarshalJSON accepts a string, an array of strings or null.
func (t *AISkillTeams) UnmarshalJSON(data []byte) error {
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
		*t = AISkillTeams{single}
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
	*t = AISkillTeams(many)
	return nil
}

// AISkillFile is one supporting file of a skill.
type AISkillFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// AISkillProperties are the blueprint properties of an AI skill entity that the resource manages. Properties
// outside this set (extension properties added to the blueprint) are not decoded and so never reach state.
type AISkillProperties struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Instructions         string          `json:"instructions"`
	License              string          `json:"license"`
	Compatibility        string          `json:"compatibility"`
	AllowedTools         string          `json:"allowed_tools"`
	Metadata             json.RawMessage `json:"metadata"`
	Files                []AISkillFile   `json:"files"`
	ExposeThroughPortAI  *bool           `json:"expose_through_port_ai"`
	ExposeThroughPortMCP *bool           `json:"expose_through_port_mcp"`
}

// AISkillEntity is an entity of the _ai_skill blueprint as Port returns it.
type AISkillEntity struct {
	Identifier string            `json:"identifier"`
	Title      string            `json:"title,omitempty"`
	Icon       string            `json:"icon,omitempty"`
	Team       AISkillTeams      `json:"team,omitempty"`
	Properties AISkillProperties `json:"properties"`
}

type aiSkillEnvelope struct {
	OK     bool           `json:"ok"`
	Entity *AISkillEntity `json:"entity"`
}

// AISkillAPIError is a non-2xx answer of the Port API for an AI skill request.
type AISkillAPIError struct {
	StatusCode int
	Message    string
	TraceID    string
	cause      error
}

// Error describes the status, Port's message and the trace id.
func (e *AISkillAPIError) Error() string {
	msg := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, e.Message)
	if e.TraceID != "" {
		msg += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return msg
}

// Unwrap exposes ErrNotFound for 404 and ErrConflict for 409.
func (e *AISkillAPIError) Unwrap() error { return e.cause }

func newAISkillAPIError(status int, header http.Header, raw []byte) *AISkillAPIError {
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
	apiErr := &AISkillAPIError{StatusCode: status, Message: message, TraceID: header.Get("X-Trace-Id")}
	switch status {
	case http.StatusNotFound:
		apiErr.cause = ErrNotFound
	case http.StatusConflict:
		apiErr.cause = ErrConflict
	}
	return apiErr
}

func aiSkillEntityPath(identifier string) string {
	return "/v1/blueprints/" + aiSkillBlueprint + "/entities/" + url.PathEscape(identifier)
}

// CreateAISkill creates one AI skill entity. It never upserts: an existing identifier is an error.
func (c *Client) CreateAISkill(ctx context.Context, body map[string]any) (*AISkillEntity, error) {
	query := url.Values{}
	query.Set("upsert", "false")
	raw, err := c.doAISkill(ctx, http.MethodPost, "/v1/blueprints/"+aiSkillBlueprint+"/entities", query, body)
	if err != nil {
		return nil, err
	}
	return decodeAISkill(raw)
}

// GetAISkill reads one AI skill entity. A missing entity is ErrNotFound.
func (c *Client) GetAISkill(ctx context.Context, identifier string) (*AISkillEntity, error) {
	raw, err := c.doAISkill(ctx, http.MethodGet, aiSkillEntityPath(identifier), nil, nil)
	if err != nil {
		return nil, err
	}
	return decodeAISkill(raw)
}

// PatchAISkill sends a sparse update: only the fields in body change.
func (c *Client) PatchAISkill(ctx context.Context, identifier string, body map[string]any) (*AISkillEntity, error) {
	raw, err := c.doAISkill(ctx, http.MethodPatch, aiSkillEntityPath(identifier), nil, body)
	if err != nil {
		return nil, err
	}
	return decodeAISkill(raw)
}

// DeleteAISkill deletes one AI skill entity and never cascades to dependents.
func (c *Client) DeleteAISkill(ctx context.Context, identifier string) error {
	query := url.Values{}
	query.Set("delete_dependents", "false")
	_, err := c.doAISkill(ctx, http.MethodDelete, aiSkillEntityPath(identifier), query, nil)
	return err
}

func decodeAISkill(raw []byte) (*AISkillEntity, error) {
	var env aiSkillEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decoding AI skill response: %w", err)
	}
	if env.Entity == nil {
		return nil, errors.New("decoding AI skill response: the response has no entity")
	}
	return env.Entity, nil
}

// doAISkill sends one request to the entity API. It refreshes the token once on 401 and retries 429 with
// backoff for every method (Retry-After or x-ratelimit-reset when present, exponential otherwise). It never
// re-sends a request after a 5xx or a transport error.
func (c *Client) doAISkill(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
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
		if resp.StatusCode == http.StatusTooManyRequests && attempt < aiSkillMaxAttempts {
			if err := aiSkillSleep(ctx, aiSkillRetryDelay(resp.Header, attempt)); err != nil {
				return nil, err
			}
			attempt++
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, newAISkillAPIError(resp.StatusCode, resp.Header, raw)
		}
		return raw, nil
	}
}

// aiSkillRetryDelay is how long to wait before the next try of a 429 answer.
func aiSkillRetryDelay(header http.Header, attempt int) time.Duration {
	wait := aiSkillRetryBase << (attempt - 1)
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
	if wait > aiSkillRetryCap {
		wait = aiSkillRetryCap
	}
	return wait
}

func aiSkillSleep(ctx context.Context, d time.Duration) error {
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
