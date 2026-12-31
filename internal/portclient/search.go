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
	// searchMaxAttempts is the number of times one search is sent when Port answers 429.
	searchMaxAttempts = 6
	// searchBaseBackoff is the first wait when a 429 carries no usable rate-limit header; it doubles per attempt.
	searchBaseBackoff = time.Second
	// searchMaxBackoff caps the header-less exponential wait.
	searchMaxBackoff = 30 * time.Second
	// searchMaxWait caps every wait, whether it comes from a header or from the backoff.
	searchMaxWait = 60 * time.Second
	// searchEpochThreshold tells an epoch-seconds x-ratelimit-reset value from a relative one.
	searchEpochThreshold = 1_000_000_000
	// searchEpochLimit bounds an epoch value that can be converted safely (year 5138).
	searchEpochLimit = 100_000_000_000
)

// searchSleep waits for d or until ctx ends. It is a variable so unit tests can record waits.
var searchSleep = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// searchNow returns the current time. It is a variable so unit tests can fix the clock.
var searchNow = time.Now

// SearchEntitiesRequest is one entity search: the two body fields and the query options.
type SearchEntitiesRequest struct {
	// Combinator is "and" or "or".
	Combinator string
	// Rules is the JSON array of search rules, sent as given.
	Rules json.RawMessage
	// Include and Exclude are sent as one query parameter per element, in order.
	Include []string
	Exclude []string
	// ExcludeCalculatedProperties and AttachTitleToRelation are sent only when non-nil.
	ExcludeCalculatedProperties *bool
	AttachTitleToRelation       *bool
}

// SearchEntity is one entity of a search response. Fields stay raw so the caller decides how to read each JSON kind.
type SearchEntity struct {
	Identifier json.RawMessage `json:"identifier"`
	Blueprint  json.RawMessage `json:"blueprint"`
	Title      json.RawMessage `json:"title"`
	Icon       json.RawMessage `json:"icon"`
	Team       json.RawMessage `json:"team"`
	Properties json.RawMessage `json:"properties"`
	Relations  json.RawMessage `json:"relations"`
}

// SearchEntitiesResponse is the 200 body of POST /v1/entities/search.
type SearchEntitiesResponse struct {
	OK                 bool            `json:"ok"`
	Entities           *[]SearchEntity `json:"entities"`
	MatchingBlueprints []string        `json:"matchingBlueprints"`
	FailedBlueprints   []string        `json:"failedBlueprints"`

	// TraceID is the X-Trace-Id response header.
	TraceID string `json:"-"`
}

// SearchAPIError is a non-2xx answer (or an unreadable 200) from the search route.
type SearchAPIError struct {
	StatusCode int
	Code       string
	Message    string
	TraceID    string
}

func (e *SearchAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = "no message"
	}
	out := fmt.Sprintf("Port API returned HTTP %d: %s", e.StatusCode, msg)
	if e.TraceID != "" {
		out += " (trace_id=" + e.TraceID + ")"
	}
	return out
}

// SearchEntities runs one entity search: POST /v1/entities/search. Only a 429 is sent again (Port rejects it
// before processing, so the repeat is safe); any other failure, 5xx included, is returned after one request.
func (c *Client) SearchEntities(ctx context.Context, req SearchEntitiesRequest) (*SearchEntitiesResponse, error) {
	rules := bytes.TrimSpace(req.Rules)
	if len(rules) == 0 {
		return nil, errors.New("search rules are empty")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, rules); err != nil {
		return nil, fmt.Errorf("search rules are not valid JSON: %w", err)
	}
	body, err := json.Marshal(struct {
		Combinator string          `json:"combinator"`
		Rules      json.RawMessage `json:"rules"`
	}{Combinator: req.Combinator, Rules: compact.Bytes()})
	if err != nil {
		return nil, fmt.Errorf("encoding search request: %w", err)
	}

	target := c.baseURL + "/v1/entities/search"
	if query := searchQuery(req); query != "" {
		target += "?" + query
	}

	token, err := c.bearerToken(ctx)
	if err != nil {
		return nil, err
	}

	reauthenticated := false
	for attempt := 1; ; {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		traceID := resp.Header.Get("X-Trace-Id")

		switch {
		case resp.StatusCode == http.StatusUnauthorized && c.staticToken == "" && !reauthenticated:
			reauthenticated = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			if token, err = c.bearerToken(ctx); err != nil {
				return nil, err
			}
			continue
		case resp.StatusCode == http.StatusTooManyRequests && attempt < searchMaxAttempts:
			wait := searchRetryWait(resp.Header, attempt)
			if err := searchSleep(ctx, wait); err != nil {
				return nil, fmt.Errorf("waiting to retry after HTTP 429: %w", err)
			}
			attempt++
			continue
		case resp.StatusCode < 200 || resp.StatusCode >= 300:
			return nil, searchErrorFromResponse(resp.StatusCode, raw, traceID)
		}

		if readErr != nil {
			return nil, &SearchAPIError{StatusCode: resp.StatusCode, Message: "reading the response body failed: " + readErr.Error(), TraceID: traceID}
		}
		var out SearchEntitiesResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, &SearchAPIError{StatusCode: resp.StatusCode, Message: "the response is not a valid search result: " + err.Error(), TraceID: traceID}
		}
		out.TraceID = traceID
		return &out, nil
	}
}

// searchQuery builds the query string: repeated include/exclude parameters, booleans only when set.
func searchQuery(req SearchEntitiesRequest) string {
	values := url.Values{}
	for _, v := range req.Include {
		values.Add("include", v)
	}
	for _, v := range req.Exclude {
		values.Add("exclude", v)
	}
	if req.ExcludeCalculatedProperties != nil {
		values.Set("exclude_calculated_properties", strconv.FormatBool(*req.ExcludeCalculatedProperties))
	}
	if req.AttachTitleToRelation != nil {
		values.Set("attach_title_to_relation", strconv.FormatBool(*req.AttachTitleToRelation))
	}
	return values.Encode()
}

// searchRetryWait is how long to wait after the attempt-th 429: Retry-After seconds, else x-ratelimit-reset
// (seconds, or epoch seconds), else exponential backoff. Headers are optional; every wait is capped.
func searchRetryWait(h http.Header, attempt int) time.Duration {
	if secs, ok := searchHeaderSeconds(h.Get("Retry-After")); ok {
		return searchWaitFor(secs)
	}
	if secs, ok := searchHeaderSeconds(h.Get("x-ratelimit-reset")); ok {
		if secs > searchEpochLimit {
			return searchMaxWait
		}
		if secs > searchEpochThreshold {
			return searchWaitFor(float64(time.Unix(int64(secs), 0).Sub(searchNow())) / float64(time.Second))
		}
		return searchWaitFor(secs)
	}
	wait := searchBaseBackoff << (attempt - 1)
	if wait > searchMaxBackoff {
		wait = searchMaxBackoff
	}
	return searchCapWait(wait)
}

func searchHeaderSeconds(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	secs, err := strconv.ParseFloat(value, 64)
	if err != nil || secs < 0 {
		return 0, false
	}
	return secs, true
}

// searchWaitFor converts seconds to a wait between zero and searchMaxWait.
func searchWaitFor(secs float64) time.Duration {
	if secs <= 0 {
		return 0
	}
	if secs >= searchMaxWait.Seconds() {
		return searchMaxWait
	}
	return time.Duration(secs * float64(time.Second))
}

func searchCapWait(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if d > searchMaxWait {
		return searchMaxWait
	}
	return d
}

func searchErrorFromResponse(status int, raw []byte, traceID string) *SearchAPIError {
	apiErr := &SearchAPIError{StatusCode: status, TraceID: traceID}
	var envelope struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil {
		apiErr.Code = envelope.Error
		apiErr.Message = envelope.Message
	}
	return apiErr
}
