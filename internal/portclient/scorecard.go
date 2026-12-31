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

// Scorecard is a Port scorecard as the single-scorecard GET returns it. The list-valued and object-valued fields stay raw
// JSON so the provider owns their decoding and a server addition never breaks a read.
type Scorecard struct {
	Identifier string
	Title      string
	Filter     json.RawMessage
	Levels     json.RawMessage
	Rules      json.RawMessage
	Properties json.RawMessage
	Relations  json.RawMessage
	CreatedAt  *string
	CreatedBy  *string
	UpdatedAt  *string
	UpdatedBy  *string
}

// ScorecardWrite is the complete body of a scorecard POST or PUT. Optional fields are left out when empty.
type ScorecardWrite struct {
	Identifier string          `json:"identifier"`
	Title      string          `json:"title"`
	Rules      json.RawMessage `json:"rules"`
	Filter     json.RawMessage `json:"filter,omitempty"`
	Levels     json.RawMessage `json:"levels,omitempty"`
	Properties json.RawMessage `json:"properties,omitempty"`
	Relations  json.RawMessage `json:"relations,omitempty"`
}

// ScorecardAPIError is a non-2xx answer of the scorecard operations, with Port's message, error code and trace id.
type ScorecardAPIError struct {
	StatusCode  int
	Code        string
	Message     string
	TraceID     string
	DetailsPath []any
}

func (e *ScorecardAPIError) Error() string {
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
func (e *ScorecardAPIError) Is(target error) bool {
	return (target == ErrNotFound && e.StatusCode == http.StatusNotFound) ||
		(target == ErrConflict && e.StatusCode == http.StatusConflict)
}

// ScorecardReadAfterWriteError reports that a write succeeded but the read that follows it did not.
type ScorecardReadAfterWriteError struct {
	Operation string
	Err       error
}

func (e *ScorecardReadAfterWriteError) Error() string {
	return fmt.Sprintf("scorecard %s succeeded but reading it back failed: %v", e.Operation, e.Err)
}

func (e *ScorecardReadAfterWriteError) Unwrap() error { return e.Err }

// ScorecardAmbiguousCreateError reports that a POST failed with a server or transport error and that a scorecard with
// the identifier exists but does not match the request, so it is not provably this request's work.
type ScorecardAmbiguousCreateError struct {
	Err error
}

func (e *ScorecardAmbiguousCreateError) Error() string {
	return fmt.Sprintf("creating the scorecard failed (%v) and a scorecard with this identifier exists that does not match the request", e.Err)
}

func (e *ScorecardAmbiguousCreateError) Unwrap() error { return e.Err }

const (
	scorecardMaxAttempts = 4
	scorecardTimeout     = 2 * time.Minute
)

// scorecardBackoffBase is the first retry delay when Port sends no Retry-After or x-ratelimit-reset header.
var scorecardBackoffBase = 250 * time.Millisecond

// CreateScorecard sends one POST and reads the scorecard back. A POST is never replayed after a server or transport
// error: at most one GET decides whether the scorecard was created from this very request.
func (c *Client) CreateScorecard(ctx context.Context, blueprint string, body ScorecardWrite) (*Scorecard, error) {
	collection := scorecardCollectionPath(blueprint)
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encoding scorecard: %w", err)
	}
	raw, err := c.scorecardRequest(ctx, http.MethodPost, collection, encoded)
	if err != nil {
		var apiErr *ScorecardAPIError
		if errors.As(err, &apiErr) && apiErr.StatusCode < 500 {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, err
		}
		got, readErr := c.GetScorecard(ctx, blueprint, body.Identifier)
		switch {
		case errors.Is(readErr, ErrNotFound):
			return nil, err
		case readErr != nil:
			return nil, err
		case scorecardCovers(encoded, got):
			return got, nil
		default:
			return nil, &ScorecardAmbiguousCreateError{Err: err}
		}
	}
	if err := scorecardCheckWriteResponse(raw); err != nil {
		return nil, fmt.Errorf("scorecard create: %w", err)
	}
	got, err := c.GetScorecard(ctx, blueprint, body.Identifier)
	if err != nil {
		return nil, &ScorecardReadAfterWriteError{Operation: "create", Err: err}
	}
	return got, nil
}

// GetScorecard reads one scorecard. A 404 satisfies errors.Is(err, ErrNotFound).
func (c *Client) GetScorecard(ctx context.Context, blueprint, identifier string) (*Scorecard, error) {
	raw, err := c.scorecardRequest(ctx, http.MethodGet, scorecardItemPath(blueprint, identifier), nil)
	if err != nil {
		return nil, err
	}
	card, err := scorecardDecodeEnvelope(raw)
	if err != nil {
		return nil, fmt.Errorf("reading scorecard %q of blueprint %q: %w", identifier, blueprint, err)
	}
	return card, nil
}

// UpdateScorecard sends one PUT with the complete scorecard and reads it back.
func (c *Client) UpdateScorecard(ctx context.Context, blueprint, identifier string, body ScorecardWrite) (*Scorecard, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encoding scorecard: %w", err)
	}
	raw, err := c.scorecardRequest(ctx, http.MethodPut, scorecardItemPath(blueprint, identifier), encoded)
	if err != nil {
		return nil, err
	}
	if err := scorecardCheckWriteResponse(raw); err != nil {
		return nil, fmt.Errorf("scorecard update: %w", err)
	}
	got, err := c.GetScorecard(ctx, blueprint, identifier)
	if err != nil {
		return nil, &ScorecardReadAfterWriteError{Operation: "update", Err: err}
	}
	return got, nil
}

// DeleteScorecard deletes one scorecard. An already absent scorecard is success.
func (c *Client) DeleteScorecard(ctx context.Context, blueprint, identifier string) error {
	_, err := c.scorecardRequest(ctx, http.MethodDelete, scorecardItemPath(blueprint, identifier), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// ListScorecards lists the scorecards of one blueprint. Any answer that is not {"ok":true,"scorecards":[…]} is an error.
func (c *Client) ListScorecards(ctx context.Context, blueprint string) ([]Scorecard, error) {
	raw, err := c.scorecardRequest(ctx, http.MethodGet, scorecardCollectionPath(blueprint), nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		OK         *bool             `json:"ok"`
		Scorecards []json.RawMessage `json:"scorecards"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.OK == nil || !*envelope.OK || envelope.Scorecards == nil {
		return nil, fmt.Errorf("unexpected scorecard list response for blueprint %q: expected {\"ok\":true,\"scorecards\":[…]}", blueprint)
	}
	cards := make([]Scorecard, 0, len(envelope.Scorecards))
	for i, entry := range envelope.Scorecards {
		card, err := scorecardDecodeObject(entry, false)
		if err != nil {
			return nil, fmt.Errorf("decoding scorecard %d of the list of blueprint %q: %w", i, blueprint, err)
		}
		cards = append(cards, *card)
	}
	return cards, nil
}

func scorecardCollectionPath(blueprint string) string {
	return "/v1/blueprints/" + url.PathEscape(blueprint) + "/scorecards"
}

func scorecardItemPath(blueprint, identifier string) string {
	return scorecardCollectionPath(blueprint) + "/" + url.PathEscape(identifier)
}

// scorecardCheckWriteResponse accepts the empty body and any JSON object that does not say ok:false. The spec declares
// no 2xx response for the writes, and state always comes from the read that follows.
func scorecardCheckWriteResponse(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var envelope struct {
		OK *bool `json:"ok"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return fmt.Errorf("unexpected response body %q", scorecardSnippet(trimmed))
	}
	if envelope.OK != nil && !*envelope.OK {
		return fmt.Errorf("port answered ok:false: %s", scorecardSnippet(trimmed))
	}
	return nil
}

func scorecardSnippet(raw []byte) string {
	text := string(raw)
	if len(text) > 200 {
		return text[:200] + "…"
	}
	return text
}

func scorecardDecodeEnvelope(raw []byte) (*Scorecard, error) {
	var envelope struct {
		OK        *bool           `json:"ok"`
		Scorecard json.RawMessage `json:"scorecard"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("unexpected response body %q", scorecardSnippet(raw))
	}
	if envelope.OK == nil || !*envelope.OK {
		return nil, fmt.Errorf("unexpected response: expected {\"ok\":true,\"scorecard\":{…}}, got %q", scorecardSnippet(raw))
	}
	if len(bytes.TrimSpace(envelope.Scorecard)) == 0 {
		return nil, errors.New("unexpected response: the scorecard object is missing")
	}
	return scorecardDecodeObject(envelope.Scorecard, true)
}

func scorecardDecodeObject(raw json.RawMessage, requireIdentifier bool) (*Scorecard, error) {
	var wire struct {
		Identifier string          `json:"identifier"`
		Title      string          `json:"title"`
		Filter     json.RawMessage `json:"filter"`
		Levels     json.RawMessage `json:"levels"`
		Rules      json.RawMessage `json:"rules"`
		Properties json.RawMessage `json:"properties"`
		Relations  json.RawMessage `json:"relations"`
		CreatedAt  json.RawMessage `json:"createdAt"`
		CreatedBy  json.RawMessage `json:"createdBy"`
		UpdatedAt  json.RawMessage `json:"updatedAt"`
		UpdatedBy  json.RawMessage `json:"updatedBy"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("the scorecard object is not valid: %w", err)
	}
	if requireIdentifier && wire.Identifier == "" {
		return nil, errors.New("the scorecard object has no identifier")
	}
	return &Scorecard{
		Identifier: wire.Identifier,
		Title:      wire.Title,
		Filter:     wire.Filter,
		Levels:     wire.Levels,
		Rules:      wire.Rules,
		Properties: wire.Properties,
		Relations:  wire.Relations,
		CreatedAt:  scorecardString(wire.CreatedAt),
		CreatedBy:  scorecardString(wire.CreatedBy),
		UpdatedAt:  scorecardString(wire.UpdatedAt),
		UpdatedBy:  scorecardString(wire.UpdatedBy),
	}, nil
}

func scorecardString(raw json.RawMessage) *string {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil || value == "" {
		return nil
	}
	return &value
}

// scorecardCovers reports whether the scorecard answers the request: identifier and title are equal and every value
// the request sent is present with an equal value. Server additions and empty request values do not matter.
func scorecardCovers(request []byte, got *Scorecard) bool {
	var want map[string]json.RawMessage
	if err := json.Unmarshal(request, &want); err != nil {
		return false
	}
	have := map[string]json.RawMessage{
		"identifier": scorecardMarshal(got.Identifier),
		"title":      scorecardMarshal(got.Title),
		"rules":      got.Rules,
		"filter":     got.Filter,
		"levels":     got.Levels,
		"properties": got.Properties,
		"relations":  got.Relations,
	}
	for key, value := range want {
		if !scorecardJSONCovers(value, have[key]) {
			return false
		}
	}
	return true
}

func scorecardMarshal(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func scorecardJSONCovers(want, got json.RawMessage) bool {
	var wantValue, gotValue any
	if err := scorecardDecode(want, &wantValue); err != nil {
		return false
	}
	if len(bytes.TrimSpace(got)) > 0 {
		if err := scorecardDecode(got, &gotValue); err != nil {
			return false
		}
	}
	return scorecardValueCovers(wantValue, gotValue)
}

func scorecardDecode(raw json.RawMessage, into *any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(into)
}

func scorecardEmptyValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case map[string]any:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	default:
		return false
	}
}

func scorecardValueCovers(want, got any) bool {
	if scorecardEmptyValue(want) && scorecardEmptyValue(got) {
		return true
	}
	switch wanted := want.(type) {
	case map[string]any:
		gotten, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range wanted {
			if !scorecardValueCovers(value, gotten[key]) {
				return false
			}
		}
		return true
	case []any:
		gotten, ok := got.([]any)
		if !ok || len(gotten) != len(wanted) {
			return false
		}
		for i := range wanted {
			if !scorecardValueCovers(wanted[i], gotten[i]) {
				return false
			}
		}
		return true
	default:
		return want == got
	}
}

// scorecardRequest sends one request with its own 2 minute deadline. It retries 429 for every method, and server or
// transport errors only for methods that are safe to repeat; a POST is sent exactly once unless Port answered 429.
func (c *Client) scorecardRequest(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, scorecardTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	idempotent := method != http.MethodPost
	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}
	refreshed := false
	for attempt := 1; ; attempt++ {
		status, header, raw, sendErr := c.scorecardSend(ctx, method, path, body, token)
		if sendErr != nil {
			if !idempotent || attempt >= scorecardMaxAttempts || ctx.Err() != nil {
				return nil, sendErr
			}
			if waitErr := scorecardWait(ctx, scorecardRetryDelay(nil, attempt, time.Now()), deadline); waitErr != nil {
				return nil, sendErr
			}
			continue
		}
		if status >= 200 && status < 300 {
			return raw, nil
		}
		apiErr := scorecardAPIError(status, header, raw)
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
		retry := status == http.StatusTooManyRequests || (idempotent && status >= 500)
		if !retry || attempt >= scorecardMaxAttempts {
			return nil, apiErr
		}
		if waitErr := scorecardWait(ctx, scorecardRetryDelay(header, attempt, time.Now()), deadline); waitErr != nil {
			return nil, apiErr
		}
	}
}

func (c *Client) scorecardSend(ctx context.Context, method, path string, body []byte, token string) (int, http.Header, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("creating scorecard request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("calling Port scorecard API: %w", err)
	}
	raw, readErr := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if readErr != nil {
		return 0, nil, nil, fmt.Errorf("reading scorecard response: %w", readErr)
	}
	if closeErr != nil {
		return 0, nil, nil, fmt.Errorf("closing scorecard response: %w", closeErr)
	}
	return resp.StatusCode, resp.Header, raw, nil
}

func scorecardAPIError(status int, header http.Header, raw []byte) *ScorecardAPIError {
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Details struct {
			Path []any `json:"path"`
		} `json:"details"`
	}
	_ = json.Unmarshal(raw, &body)
	return &ScorecardAPIError{
		StatusCode:  status,
		Code:        body.Error,
		Message:     body.Message,
		TraceID:     header.Get("X-Trace-Id"),
		DetailsPath: body.Details.Path,
	}
}

// scorecardRetryDelay is the wait before the next attempt: Retry-After (seconds or HTTP date) or x-ratelimit-reset
// (seconds) when Port sends one, otherwise exponential backoff.
func scorecardRetryDelay(header http.Header, attempt int, now time.Time) time.Duration {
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
	return scorecardBackoffBase << (attempt - 1)
}

// scorecardWait sleeps for delay. It refuses to wait past the request deadline, so the caller returns the error it has.
func scorecardWait(ctx context.Context, delay time.Duration, deadline time.Time) error {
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
