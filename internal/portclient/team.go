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

// teamFieldsQuery asks Port for every field the provider stores. A GET with a `fields` parameter returns only
// the listed fields, so a field missing here would be absent from state.
const teamFieldsQuery = "fields=name&fields=description&fields=provider&fields=createdAt&fields=updatedAt&fields=users.email"

// teamListFieldsQuery is the list route's field set. Members are not read by the list resource.
const teamListFieldsQuery = "fields=name&fields=description&fields=provider&fields=createdAt&fields=updatedAt"

const teamMaxAttempts = 5

var (
	// teamRetryBase and teamRetryMax bound the wait between 429 retries when Port sends no rate limit header.
	// They are variables so unit tests can shrink them.
	teamRetryBase = 500 * time.Millisecond
	teamRetryMax  = 30 * time.Second
)

// Team is a Port team as the provider stores it.
type Team struct {
	Name        string
	Description string
	Provider    string
	CreatedAt   string
	UpdatedAt   string
	// Users holds the e-mail address of every member Port returned.
	Users []string
}

// teamWire is the response shape of the teams routes. Members are objects on POST, PATCH and fields=users.* reads.
type teamWire struct {
	Name        string          `json:"name"`
	Description *string         `json:"description"`
	Provider    *string         `json:"provider"`
	CreatedAt   *string         `json:"createdAt"`
	UpdatedAt   *string         `json:"updatedAt"`
	Users       json.RawMessage `json:"users"`
}

// UnmarshalJSON decodes a team, tolerating members given as objects or as plain e-mail strings.
func (t *Team) UnmarshalJSON(data []byte) error {
	var w teamWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*t = Team{Name: w.Name}
	if w.Description != nil {
		t.Description = *w.Description
	}
	if w.Provider != nil {
		t.Provider = *w.Provider
	}
	if w.CreatedAt != nil {
		t.CreatedAt = *w.CreatedAt
	}
	if w.UpdatedAt != nil {
		t.UpdatedAt = *w.UpdatedAt
	}
	users, err := decodeTeamUsers(w.Users)
	if err != nil {
		return err
	}
	t.Users = users
	return nil
}

func decodeTeamUsers(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil, fmt.Errorf("decoding team users: %w", err)
	}
	out := make([]string, 0, len(elems))
	for _, el := range elems {
		var email string
		var asString string
		if err := json.Unmarshal(el, &asString); err == nil {
			email = asString
		} else {
			var asObject struct {
				Email string `json:"email"`
			}
			if err := json.Unmarshal(el, &asObject); err != nil {
				return nil, fmt.Errorf("decoding team user: %w", err)
			}
			email = asObject.Email
		}
		if email != "" {
			out = append(out, email)
		}
	}
	return out, nil
}

// TeamAPIError is a failed response of a teams route: the HTTP status, Port's message and the trace id.
type TeamAPIError struct {
	ServerError
	Status int
	cause  error
}

// Error describes the failure with its HTTP status.
func (e *TeamAPIError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.ServerError.Error())
}

// Unwrap lets errors.Is match ErrNotFound (404) and ErrConflict (409).
func (e *TeamAPIError) Unwrap() error { return e.cause }

// CreateTeam creates a team with one POST. The request is never repeated after a 5xx or a transport error: the
// caller reads the team back once to learn whether Port wrote it.
func (c *Client) CreateTeam(ctx context.Context, body map[string]any) (*Team, error) {
	raw, err := c.teamDo(ctx, http.MethodPost, "/v1/teams", body)
	if err != nil {
		return nil, err
	}
	return decodeTeamEnvelope(raw, "create")
}

// GetTeam reads a team with every field the provider stores, members included.
func (c *Client) GetTeam(ctx context.Context, name string) (*Team, error) {
	path := "/v1/teams/" + url.PathEscape(name) + "?" + teamFieldsQuery
	raw, err := c.teamDo(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return decodeTeamEnvelope(raw, "read")
}

// ListTeams reads every team (the route is not paginated). Members are not requested.
func (c *Client) ListTeams(ctx context.Context) ([]Team, error) {
	path := "/v1/teams?" + teamListFieldsQuery
	raw, err := c.teamDo(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		OK    bool   `json:"ok"`
		Teams []Team `json:"teams"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding team list response: %w", err)
	}
	if !envelope.OK {
		return nil, errors.New("team list response not ok")
	}
	return envelope.Teams, nil
}

// PatchTeam sends one sparse update. A nil map value is sent as JSON null (removes the description).
func (c *Client) PatchTeam(ctx context.Context, name string, body map[string]any) (*Team, error) {
	path := "/v1/teams/" + url.PathEscape(name)
	raw, err := c.teamDo(ctx, http.MethodPatch, path, body)
	if err != nil {
		return nil, err
	}
	return decodeTeamEnvelope(raw, "update")
}

// DeleteTeam deletes only the team: one DELETE, no query string. A missing team returns ErrNotFound.
func (c *Client) DeleteTeam(ctx context.Context, name string) error {
	path := "/v1/teams/" + url.PathEscape(name)
	_, err := c.teamDo(ctx, http.MethodDelete, path, nil)
	return err
}

func decodeTeamEnvelope(raw []byte, op string) (*Team, error) {
	var envelope struct {
		OK   bool  `json:"ok"`
		Team *Team `json:"team"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding team %s response: %w", op, err)
	}
	if !envelope.OK || envelope.Team == nil {
		return nil, fmt.Errorf("team %s response has no team", op)
	}
	return envelope.Team, nil
}

// teamDo sends one request to a teams route. A 429 was not processed by Port, so it is retried on every method,
// honouring Retry-After and x-ratelimit-reset. Nothing else is retried: a POST is never sent twice, and one 401
// refreshes the access token once.
func (c *Client) teamDo(ctx context.Context, method, path string, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		payload = encoded
	}

	refreshed := false
	attempt := 0
	for {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if payload != nil {
			reader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		status := resp.StatusCode

		if status == http.StatusTooManyRequests && attempt+1 < teamMaxAttempts {
			wait := teamRetryDelay(resp.Header, attempt)
			attempt++
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if status == http.StatusUnauthorized && c.staticToken == "" && !refreshed {
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		return teamResult(status, raw, resp.Header)
	}
}

func teamResult(status int, raw []byte, header http.Header) ([]byte, error) {
	if status >= 200 && status < 300 {
		return raw, nil
	}
	apiErr := &TeamAPIError{Status: status}
	_ = json.Unmarshal(raw, &apiErr.ServerError)
	apiErr.TraceID = header.Get("X-Trace-Id")
	if apiErr.Message == "" {
		apiErr.Message = fmt.Sprintf("Port API returned HTTP %d", status)
	}
	switch status {
	case http.StatusNotFound:
		apiErr.cause = ErrNotFound
	case http.StatusConflict:
		apiErr.cause = ErrConflict
	}
	return nil, apiErr
}

// teamRetryDelay is how long to wait before retrying a 429: Retry-After (seconds or HTTP date), else
// x-ratelimit-reset (seconds, or a Unix time), else exponential backoff with jitter. The wait is capped.
func teamRetryDelay(h http.Header, attempt int) time.Duration {
	if d, ok := parseTeamRetryAfter(h.Get("Retry-After")); ok {
		return min(d, teamRetryMax)
	}
	if v := strings.TrimSpace(h.Get("X-Ratelimit-Reset")); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
			if n > 1e9 { // a Unix time, not a number of seconds
				n -= float64(time.Now().Unix())
			}
			if n >= 0 {
				return min(time.Duration(n*float64(time.Second)), teamRetryMax)
			}
		}
	}
	backoff := teamRetryBase << attempt
	jitter := time.Duration(rand.Int64N(int64(teamRetryBase) + 1)) //nolint:gosec // retry jitter, not a security value
	return min(backoff+jitter, teamRetryMax)
}

func parseTeamRetryAfter(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
		return time.Duration(n * float64(time.Second)), true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0), true
	}
	return 0, false
}
