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

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// ErrScorecardGroupUnusableBody is returned when a successful scorecard group response carries no usable group:
// neither a "scorecardGroup" key nor a top-level object with an identifier.
var ErrScorecardGroupUnusableBody = errors.New("port: scorecard group response body is unusable")

const (
	scorecardGroupMaxRateLimitAttempts  = 6
	scorecardGroupMaxServerAttempts     = 3
	scorecardGroupMaxEnablementAttempts = 6
	scorecardGroupMaxWait               = 60 * time.Second
	scorecardGroupMaxBackoff            = 30 * time.Second
)

// Timing hooks. Tests replace them so retries do not wait.
var (
	scorecardGroupBaseDelay = time.Second
	scorecardGroupSleep     = func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
)

// ScorecardGroupAPIError is a non-2xx answer of a /v1/scorecard-groups operation.
type ScorecardGroupAPIError struct {
	StatusCode  int
	Code        string
	Message     string
	DetailsPath string
	TraceID     string
}

func (e *ScorecardGroupAPIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = "no error message"
	}
	out := fmt.Sprintf("Port API returned HTTP %d", e.StatusCode)
	if e.Code != "" {
		out += " (" + e.Code + ")"
	}
	out += ": " + msg
	if e.TraceID != "" {
		out += " (trace_id=" + e.TraceID + ")"
	}
	return out
}

// Is lets errors.Is(err, ErrNotFound) and errors.Is(err, ErrConflict) match the status codes.
func (e *ScorecardGroupAPIError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrConflict:
		return e.StatusCode == http.StatusConflict
	default:
		return false
	}
}

// ScorecardGroupTransportError is a failure to get any HTTP answer (connection error, timeout, cancelled context).
type ScorecardGroupTransportError struct {
	Err error
}

func (e *ScorecardGroupTransportError) Error() string {
	return "calling Port API: " + e.Err.Error()
}

func (e *ScorecardGroupTransportError) Unwrap() error { return e.Err }

// IsScorecardGroupAmbiguous reports whether a failed write may still have been processed by Port: a 5xx answer or
// no answer at all.
func IsScorecardGroupAmbiguous(err error) bool {
	var apiErr *ScorecardGroupAPIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500
	}
	var transportErr *ScorecardGroupTransportError
	return errors.As(err, &transportErr)
}

// ScorecardGroupText decodes a JSON string and ignores any other JSON type, so an unexpected timestamp format
// never fails the whole group.
type ScorecardGroupText string

// UnmarshalJSON implements json.Unmarshaler.
func (t *ScorecardGroupText) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return nil //nolint:nilerr // non-string values are ignored on purpose
	}
	*t = ScorecardGroupText(s)
	return nil
}

// ScorecardGroupLevel is one level of a scorecard group.
type ScorecardGroupLevel struct {
	Title string `json:"title"`
	Color string `json:"color"`
}

// ScorecardGroupQuery is a rule query or a filter: a combinator over raw JSON conditions.
type ScorecardGroupQuery struct {
	Combinator string            `json:"combinator"`
	Conditions []json.RawMessage `json:"conditions"`
}

// ScorecardGroupRule is one rule of a scorecard group member.
type ScorecardGroupRule struct {
	Identifier  string                     `json:"identifier"`
	Title       string                     `json:"title"`
	Description *ScorecardGroupText        `json:"description,omitempty"`
	Level       string                     `json:"level"`
	Query       ScorecardGroupQuery        `json:"query"`
	Properties  map[string]json.RawMessage `json:"properties,omitempty"`
	Relations   map[string]json.RawMessage `json:"relations,omitempty"`
}

// ScorecardGroupMember is one member scorecard of a group in the per-blueprint shape.
type ScorecardGroupMember struct {
	Filter *ScorecardGroupQuery `json:"filter,omitempty"`
	Rules  []ScorecardGroupRule `json:"rules"`
}

// ScorecardGroup is the group as Port returns it: the shared shape (Blueprints, Rules, Filters) when every member
// has the same rules, the per-blueprint shape (Scorecards) otherwise.
type ScorecardGroup struct {
	Identifier          string                           `json:"identifier"`
	Title               string                           `json:"title"`
	Levels              []ScorecardGroupLevel            `json:"levels,omitempty"`
	Blueprints          []string                         `json:"blueprints,omitempty"`
	Rules               []ScorecardGroupRule             `json:"rules,omitempty"`
	Filters             map[string]*ScorecardGroupQuery  `json:"filters,omitempty"`
	Scorecards          map[string]*ScorecardGroupMember `json:"scorecards,omitempty"`
	GroupProperties     map[string]json.RawMessage       `json:"groupProperties,omitempty"`
	ScorecardProperties map[string]json.RawMessage       `json:"scorecardProperties,omitempty"`
	GroupRelations      map[string]json.RawMessage       `json:"groupRelations,omitempty"`
	ScorecardRelations  map[string]json.RawMessage       `json:"scorecardRelations,omitempty"`
	CreatedAt           *ScorecardGroupText              `json:"createdAt,omitempty"`
	CreatedBy           *ScorecardGroupText              `json:"createdBy,omitempty"`
	UpdatedAt           *ScorecardGroupText              `json:"updatedAt,omitempty"`
	UpdatedBy           *ScorecardGroupText              `json:"updatedBy,omitempty"`
}

// ScorecardGroupResponse is the decoded answer of a read or write. Disbanded is true when Port answered
// {"scorecardGroup": null}: the group was converted to a standalone scorecard.
type ScorecardGroupResponse struct {
	Group     *ScorecardGroup
	Disbanded bool
}

// CheckScorecardGroupsEnabled lists the scorecard groups and ignores the body. A 2xx answer means the organization
// has scorecard groups enabled; the provider never enables them.
//
// Port builds the list from the groups and their member scorecards, so while another client creates or deletes a
// group the list can answer 404 "Entity with identifier <blueprint>_<group> was not found" for a member that does not
// exist yet (or no longer). That answer says nothing about enablement, so a 404 that does not name a missing
// blueprint is retried with backoff before it is returned. A 404 for a missing blueprint (the disabled case), 403 and
// every other status are returned at once.
func (c *Client) CheckScorecardGroupsEnabled(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		_, err := c.scorecardGroupRequest(ctx, http.MethodGet, "/v1/scorecard-groups", nil)
		if err == nil {
			return nil
		}
		if attempt >= scorecardGroupMaxEnablementAttempts || !isTransientScorecardGroupListNotFound(err) {
			return err
		}
		tflog.Debug(ctx, "retrying the scorecard group enablement check after a transient 404", map[string]any{"attempt": attempt})
		if sleepErr := scorecardGroupSleep(ctx, scorecardGroupBackoff(attempt)); sleepErr != nil {
			return err
		}
	}
}

// isTransientScorecardGroupListNotFound reports a 404 of the group list that names a missing entity, not a missing
// blueprint (a disabled organization has no _scorecard_group blueprint).
func isTransientScorecardGroupListNotFound(err error) bool {
	var apiErr *ScorecardGroupAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		return false
	}
	return !strings.Contains(strings.ToLower(apiErr.Message), "blueprint")
}

// GetScorecardGroup reads one scorecard group.
func (c *Client) GetScorecardGroup(ctx context.Context, identifier string) (*ScorecardGroupResponse, error) {
	raw, err := c.scorecardGroupRequest(ctx, http.MethodGet, scorecardGroupPath(identifier), nil)
	if err != nil {
		return nil, err
	}
	return decodeScorecardGroupBody(raw)
}

// CreateScorecardGroup creates a scorecard group with one POST. A POST is never re-sent after a 5xx answer or a
// transport error.
func (c *Client) CreateScorecardGroup(ctx context.Context, body any) (*ScorecardGroupResponse, error) {
	raw, err := c.scorecardGroupRequest(ctx, http.MethodPost, "/v1/scorecard-groups", body)
	if err != nil {
		return nil, err
	}
	return decodeScorecardGroupBody(raw)
}

// CreateScorecardGroupFromScorecard converts a standalone scorecard into a scorecard group.
func (c *Client) CreateScorecardGroupFromScorecard(ctx context.Context, scorecardIdentifier string, body any) (*ScorecardGroupResponse, error) {
	path := "/v1/scorecard-groups/from-scorecard/" + url.PathEscape(scorecardIdentifier)
	raw, err := c.scorecardGroupRequest(ctx, http.MethodPost, path, body)
	if err != nil {
		return nil, err
	}
	return decodeScorecardGroupBody(raw)
}

// PutScorecardGroup replaces the complete definition of a scorecard group.
func (c *Client) PutScorecardGroup(ctx context.Context, identifier string, body any) (*ScorecardGroupResponse, error) {
	raw, err := c.scorecardGroupRequest(ctx, http.MethodPut, scorecardGroupPath(identifier), body)
	if err != nil {
		return nil, err
	}
	return decodeScorecardGroupBody(raw)
}

// DeleteScorecardGroup deletes a scorecard group and every member scorecard.
func (c *Client) DeleteScorecardGroup(ctx context.Context, identifier string) error {
	_, err := c.scorecardGroupRequest(ctx, http.MethodDelete, scorecardGroupPath(identifier), nil)
	return err
}

func scorecardGroupPath(identifier string) string {
	return "/v1/scorecard-groups/" + url.PathEscape(identifier)
}

// decodeScorecardGroupBody reads the group out of a success body. The spec declares no 2xx response, so it accepts
// the {"scorecardGroup": {...}} envelope (null is the disband signal) and a bare group object.
func decodeScorecardGroupBody(raw []byte) (*ScorecardGroupResponse, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, fmt.Errorf("%w: expected a JSON object", ErrScorecardGroupUnusableBody)
	}
	payload := json.RawMessage(raw)
	if envelope, ok := top["scorecardGroup"]; ok {
		if bytes.Equal(bytes.TrimSpace(envelope), []byte("null")) {
			return &ScorecardGroupResponse{Disbanded: true}, nil
		}
		payload = envelope
	} else if _, ok := top["identifier"]; !ok {
		return nil, fmt.Errorf("%w: no scorecardGroup key and no identifier", ErrScorecardGroupUnusableBody)
	}
	var group ScorecardGroup
	if err := json.Unmarshal(payload, &group); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrScorecardGroupUnusableBody, err)
	}
	return &ScorecardGroupResponse{Group: &group}, nil
}

// scorecardGroupRequest sends one scorecard group operation. 429 is retried for every method (Port did not process
// it). 5xx answers and transport errors are retried only for idempotent methods: a POST that failed that way may
// have created the group and is never re-sent.
func (c *Client) scorecardGroupRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
	idempotent := method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	rateAttempts, serverAttempts := 0, 0
	authRetried := false
	for {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if body != nil {
			encoded, marshalErr := json.Marshal(body)
			if marshalErr != nil {
				return nil, fmt.Errorf("encoding request body: %w", marshalErr)
			}
			reader = bytes.NewReader(encoded)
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
			serverAttempts++
			if idempotent && serverAttempts < scorecardGroupMaxServerAttempts && ctx.Err() == nil {
				tflog.Debug(ctx, "retrying scorecard group request after a transport error", map[string]any{"method": method, "attempt": serverAttempts})
				if sleepErr := scorecardGroupSleep(ctx, scorecardGroupBackoff(serverAttempts)); sleepErr == nil {
					continue
				}
			}
			return nil, &ScorecardGroupTransportError{Err: err}
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		status := resp.StatusCode

		if status >= 200 && status < 300 {
			if readErr != nil {
				return nil, &ScorecardGroupTransportError{Err: readErr}
			}
			return raw, nil
		}
		apiErr := newScorecardGroupAPIError(status, raw, resp.Header.Get("X-Trace-Id"))

		if status == http.StatusUnauthorized && c.staticToken == "" && !authRetried {
			authRetried = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			continue
		}
		if status == http.StatusTooManyRequests {
			rateAttempts++
			if rateAttempts < scorecardGroupMaxRateLimitAttempts {
				wait := scorecardGroupRateLimitWait(resp.Header, rateAttempts)
				tflog.Debug(ctx, "retrying scorecard group request after HTTP 429", map[string]any{"method": method, "attempt": rateAttempts, "wait": wait.String()})
				if sleepErr := scorecardGroupSleep(ctx, wait); sleepErr != nil {
					return nil, apiErr
				}
				continue
			}
			return nil, apiErr
		}
		if status >= 500 && idempotent {
			serverAttempts++
			if serverAttempts < scorecardGroupMaxServerAttempts {
				tflog.Debug(ctx, "retrying scorecard group request after a server error", map[string]any{"method": method, "status": status, "attempt": serverAttempts})
				if sleepErr := scorecardGroupSleep(ctx, scorecardGroupBackoff(serverAttempts)); sleepErr != nil {
					return nil, apiErr
				}
				continue
			}
		}
		return nil, apiErr
	}
}

// scorecardGroupBackoff doubles from the base delay and never exceeds 30 seconds.
func scorecardGroupBackoff(attempt int) time.Duration {
	d := scorecardGroupBaseDelay
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= scorecardGroupMaxBackoff {
			return scorecardGroupMaxBackoff
		}
	}
	if d > scorecardGroupMaxBackoff {
		return scorecardGroupMaxBackoff
	}
	return d
}

// scorecardGroupRateLimitWait prefers Retry-After, then x-ratelimit-reset (both in seconds), then exponential
// backoff. Headers are never required. A wait is capped at 60 seconds.
func scorecardGroupRateLimitWait(h http.Header, attempt int) time.Duration {
	for _, name := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		if seconds, err := strconv.ParseFloat(strings.TrimSpace(h.Get(name)), 64); err == nil && seconds >= 0 {
			wait := time.Duration(seconds * float64(time.Second))
			if wait > scorecardGroupMaxWait {
				wait = scorecardGroupMaxWait
			}
			return wait
		}
	}
	wait := scorecardGroupBackoff(attempt)
	if wait > scorecardGroupMaxWait {
		wait = scorecardGroupMaxWait
	}
	return wait
}

func newScorecardGroupAPIError(status int, raw []byte, traceID string) *ScorecardGroupAPIError {
	apiErr := &ScorecardGroupAPIError{StatusCode: status, TraceID: traceID}
	var envelope struct {
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		apiErr.Code = envelope.Error
		apiErr.Message = envelope.Message
		apiErr.DetailsPath = scorecardGroupDetailsPath(envelope.Details)
	}
	return apiErr
}

// scorecardGroupDetailsPath reads details.path (a string or a list of segments), also from the first element of a
// details list. An unknown shape gives "".
func scorecardGroupDetailsPath(details json.RawMessage) string {
	if len(details) == 0 {
		return ""
	}
	var obj struct {
		Path json.RawMessage `json:"path"`
	}
	if json.Unmarshal(details, &obj) == nil && len(obj.Path) > 0 {
		return scorecardGroupPathText(obj.Path)
	}
	var list []struct {
		Path json.RawMessage `json:"path"`
	}
	if json.Unmarshal(details, &list) == nil && len(list) > 0 {
		return scorecardGroupPathText(list[0].Path)
	}
	return ""
}

func scorecardGroupPathText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var segments []any
	if json.Unmarshal(raw, &segments) == nil {
		parts := make([]string, 0, len(segments))
		for _, s := range segments {
			parts = append(parts, fmt.Sprint(s))
		}
		return strings.Join(parts, ".")
	}
	return ""
}
