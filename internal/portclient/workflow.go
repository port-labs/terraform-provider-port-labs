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

// Workflow is the wire representation of a Port workflow (GET, POST and PUT responses carry the same object).
// Nodes and Connections stay generic maps: the provider owns their encoding (numbers decode as json.Number).
type Workflow struct {
	Identifier                string           `json:"identifier"`
	Title                     *string          `json:"title,omitempty"`
	Icon                      *string          `json:"icon,omitempty"`
	Description               *string          `json:"description,omitempty"`
	Category                  *string          `json:"category,omitempty"`
	AllowAnyoneToViewRuns     *bool            `json:"allowAnyoneToViewRuns,omitempty"`
	Nodes                     []map[string]any `json:"nodes,omitempty"`
	Connections               []map[string]any `json:"connections,omitempty"`
	WorkflowVersionIdentifier *string          `json:"workflowVersionIdentifier,omitempty"`
	UID                       *string          `json:"uid,omitempty"`
	OrgID                     *string          `json:"orgId,omitempty"`
	CreatedAt                 *string          `json:"createdAt,omitempty"`
	CreatedBy                 *string          `json:"createdBy,omitempty"`
	UpdatedAt                 *string          `json:"updatedAt,omitempty"`
	UpdatedBy                 *string          `json:"updatedBy,omitempty"`
}

// WorkflowSummary is one item of GET /v1/workflows: the list response carries summaries only, never nodes.
type WorkflowSummary struct {
	Identifier                string  `json:"identifier"`
	Title                     *string `json:"title,omitempty"`
	Icon                      *string `json:"icon,omitempty"`
	Description               *string `json:"description,omitempty"`
	Category                  *string `json:"category,omitempty"`
	WorkflowVersionIdentifier *string `json:"workflowVersionIdentifier,omitempty"`
}

// WorkflowError is a non-2xx answer of the workflow endpoints other than 404 and 409.
type WorkflowError struct {
	Status  int
	Code    string
	Message string
	TraceID string
}

func (e *WorkflowError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = "no message"
	}
	text := fmt.Sprintf("Port API returned HTTP %d: %s", e.Status, msg)
	if e.TraceID != "" {
		text += fmt.Sprintf(" (trace_id=%s)", e.TraceID)
	}
	return text
}

const (
	workflowMaxAttempts = 5
	workflowMaxDelay    = 30 * time.Second
)

// workflowBackoffBase is the first exponential delay of a 429 without Retry-After or x-ratelimit-reset.
var workflowBackoffBase = 250 * time.Millisecond

// CreateWorkflow posts a new workflow. It never upserts and is sent once: a 5xx or a transport error is returned, never replayed.
func (c *Client) CreateWorkflow(ctx context.Context, body map[string]any) (*Workflow, error) {
	raw, err := c.workflowDo(ctx, http.MethodPost, "/v1/workflows", body)
	if err != nil {
		return nil, err
	}
	return decodeWorkflowResponse(raw)
}

// GetWorkflow reads a workflow by identifier; a missing workflow is ErrNotFound.
func (c *Client) GetWorkflow(ctx context.Context, identifier string) (*Workflow, error) {
	raw, err := c.workflowDo(ctx, http.MethodGet, workflowPath(identifier), nil)
	if err != nil {
		return nil, err
	}
	return decodeWorkflowResponse(raw)
}

// UpdateWorkflow replaces a workflow (PUT with the complete body). Every PUT creates a workflow version.
func (c *Client) UpdateWorkflow(ctx context.Context, identifier string, body map[string]any) (*Workflow, error) {
	raw, err := c.workflowDo(ctx, http.MethodPut, workflowPath(identifier), body)
	if err != nil {
		return nil, err
	}
	return decodeWorkflowResponse(raw)
}

// DeleteWorkflow removes a workflow; a missing workflow is success.
func (c *Client) DeleteWorkflow(ctx context.Context, identifier string) error {
	_, err := c.workflowDo(ctx, http.MethodDelete, workflowPath(identifier), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// WorkflowConsistencyTimeout bounds how long WaitWorkflowReadable and WaitWorkflowGone wait for Port to agree with a
// write it has just acknowledged, and WorkflowConsistencyPoll is the first delay between two reads (it doubles up
// to two seconds). Port answers a write before every read of the object reflects it.
var (
	WorkflowConsistencyTimeout = time.Minute
	WorkflowConsistencyPoll    = 250 * time.Millisecond
)

// WaitWorkflowReadable reads a workflow until Port returns it. A not-found answer is retried until
// WorkflowConsistencyTimeout, because Port can answer a GET with 404 for a moment after it acknowledged the POST;
// any other error is returned at once. After the timeout it returns ErrNotFound.
func (c *Client) WaitWorkflowReadable(ctx context.Context, identifier string) (*Workflow, error) {
	var found *Workflow
	err := workflowPollRead(ctx, identifier, func(err error) bool { return err == nil || !errors.Is(err, ErrNotFound) }, func() error {
		wf, err := c.GetWorkflow(ctx, identifier)
		if err == nil {
			found = wf
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// WaitWorkflowVersion reads a workflow until it is the version an acknowledged PUT returned. A not-found answer or an
// older version is read-after-write lag and is retried until WorkflowConsistencyTimeout; any other error is returned
// at once. When the timeout passes it returns an error that names both versions, never the stale workflow.
func (c *Client) WaitWorkflowVersion(ctx context.Context, identifier, version string) (*Workflow, error) {
	var found *Workflow
	stale := ""
	done := func(err error) bool {
		if err != nil {
			return !errors.Is(err, ErrNotFound)
		}
		return found != nil && (version == "" || (found.WorkflowVersionIdentifier != nil && *found.WorkflowVersionIdentifier == version))
	}
	err := workflowPollRead(ctx, identifier, done, func() error {
		found = nil
		wf, err := c.GetWorkflow(ctx, identifier)
		if err == nil {
			found = wf
			stale = ""
			if wf.WorkflowVersionIdentifier != nil {
				stale = *wf.WorkflowVersionIdentifier
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !done(nil) {
		return nil, fmt.Errorf("workflow %q still returned version %q %s after the update created version %q", identifier, stale, WorkflowConsistencyTimeout, version)
	}
	return found, nil
}

// WaitWorkflowGone reads a workflow until Port answers not found, after a DELETE it acknowledged. It returns nil
// when the workflow is gone and an error when it is still readable after WorkflowConsistencyTimeout.
func (c *Client) WaitWorkflowGone(ctx context.Context, identifier string) error {
	err := workflowPollRead(ctx, identifier, func(err error) bool { return err != nil }, func() error {
		_, err := c.GetWorkflow(ctx, identifier)
		return err
	})
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err == nil:
		return fmt.Errorf("workflow %q is still readable %s after the delete was acknowledged", identifier, WorkflowConsistencyTimeout)
	}
	return err
}

// workflowPollRead repeats read until done reports its error as final, or WorkflowConsistencyTimeout passes.
// It returns the last error of read (nil when the last read succeeded).
func workflowPollRead(ctx context.Context, identifier string, done func(error) bool, read func() error) error {
	deadline := time.Now().Add(WorkflowConsistencyTimeout)
	delay := WorkflowConsistencyPoll
	for {
		err := read()
		if done(err) || !time.Now().Add(delay).Before(deadline) {
			return err
		}
		if waitErr := workflowWait(ctx, delay); waitErr != nil {
			return fmt.Errorf("waiting for workflow %q: %w", identifier, waitErr)
		}
		if delay *= 2; delay > 2*time.Second {
			delay = 2 * time.Second
		}
	}
}

// ListWorkflows returns the summaries of every workflow in one request (the API has no paging parameters).
func (c *Client) ListWorkflows(ctx context.Context) ([]WorkflowSummary, error) {
	raw, err := c.workflowDo(ctx, http.MethodGet, "/v1/workflows", nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		OK        bool              `json:"ok"`
		Workflows []WorkflowSummary `json:"workflows"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decoding workflow list response: %w", err)
	}
	if !envelope.OK {
		return nil, errors.New("unexpected workflow list response: ok is false")
	}
	return envelope.Workflows, nil
}

func workflowPath(identifier string) string {
	return "/v1/workflows/" + url.PathEscape(identifier)
}

func decodeWorkflowResponse(raw []byte) (*Workflow, error) {
	var envelope struct {
		OK       bool      `json:"ok"`
		Workflow *Workflow `json:"workflow"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decoding workflow response: %w", err)
	}
	if !envelope.OK || envelope.Workflow == nil {
		return nil, errors.New("unexpected workflow response: ok is false or the workflow is missing")
	}
	return envelope.Workflow, nil
}

// workflowDo sends one workflow request. 429 is retried for every method (Retry-After, then x-ratelimit-reset, then
// exponential backoff); 5xx and transport errors are retried only for idempotent GET and DELETE, so a create is never
// replayed and a PUT never creates a second version by accident; 401 refreshes the token once.
func (c *Client) workflowDo(ctx context.Context, method, path string, body any) ([]byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
	}
	refreshed := false
	for attempt := 1; ; attempt++ {
		token, err := c.bearerToken(ctx)
		if err != nil {
			return nil, err
		}
		var reader io.Reader
		if encoded != nil {
			reader = bytes.NewReader(encoded)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
		if err != nil {
			return nil, fmt.Errorf("creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if encoded != nil {
			// Port rejects a Content-Type: application/json request that has no body (HTTP 400), so a bodyless
			// GET or DELETE carries no Content-Type.
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() == nil && workflowIdempotent(method) && attempt < workflowMaxAttempts {
				if waitErr := workflowWait(ctx, workflowBackoff(attempt)); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, fmt.Errorf("calling Port API: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		status := resp.StatusCode
		if readErr != nil && status >= 200 && status < 300 {
			return nil, fmt.Errorf("reading Port API response: %w", readErr)
		}

		switch {
		case status >= 200 && status < 300:
			return raw, nil
		case status == http.StatusUnauthorized && !refreshed && c.staticToken == "":
			refreshed = true
			c.tokenMu.Lock()
			c.accessToken = ""
			c.tokenExpiry = time.Time{}
			c.tokenMu.Unlock()
			attempt--
			continue
		case status == http.StatusTooManyRequests && attempt < workflowMaxAttempts:
			if waitErr := workflowWait(ctx, workflowRetryDelay(resp.Header, attempt)); waitErr != nil {
				return nil, waitErr
			}
			continue
		case status >= 500 && (method == http.MethodGet || method == http.MethodDelete) && attempt < workflowMaxAttempts:
			if waitErr := workflowWait(ctx, workflowBackoff(attempt)); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		return nil, workflowStatusError(status, raw, resp.Header.Get("X-Trace-Id"))
	}
}

func workflowIdempotent(method string) bool {
	return method == http.MethodGet || method == http.MethodDelete
}

func workflowStatusError(status int, raw []byte, traceID string) error {
	var se struct {
		Code    string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &se)
	if se.Message == "" {
		se.Message = fmt.Sprintf("Port API returned HTTP %d", status)
	}
	switch status {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		text := se.Message
		if traceID != "" {
			text += fmt.Sprintf(" (trace_id=%s)", traceID)
		}
		return fmt.Errorf("%w: %s", ErrConflict, text)
	}
	return &WorkflowError{Status: status, Code: se.Code, Message: se.Message, TraceID: traceID}
}

// workflowRetryDelay honours Retry-After (seconds or an HTTP date), then x-ratelimit-reset (seconds), else backs off.
func workflowRetryDelay(h http.Header, attempt int) time.Duration {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
			return workflowCapDelay(time.Duration(secs * float64(time.Second)))
		}
		if when, err := http.ParseTime(v); err == nil {
			return workflowCapDelay(time.Until(when))
		}
	}
	if v := strings.TrimSpace(h.Get("X-Ratelimit-Reset")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
			return workflowCapDelay(time.Duration(secs * float64(time.Second)))
		}
	}
	return workflowBackoff(attempt)
}

func workflowBackoff(attempt int) time.Duration {
	delay := workflowBackoffBase << (attempt - 1)
	if half := int64(delay / 2); half > 0 {
		delay += time.Duration(time.Now().UnixNano() % half)
	}
	return workflowCapDelay(delay)
}

func workflowCapDelay(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if d > workflowMaxDelay {
		return workflowMaxDelay
	}
	return d
}

func workflowWait(ctx context.Context, d time.Duration) error {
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
