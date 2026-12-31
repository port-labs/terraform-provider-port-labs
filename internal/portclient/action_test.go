// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const actionTestEnvelope = `{"ok":true,"action":{"identifier":"example-action","title":"Example","trigger":{"type":"self-service","operation":"CREATE","userInputs":{"properties":{}}},"invocationMethod":{"type":"KAFKA"}}}`

// actionTestResponse is one canned answer of the fake Port API.
type actionTestResponse struct {
	status int
	header map[string]string
	body   string
	// drop closes the connection without answering.
	drop bool
}

type actionTestRequest struct {
	method string
	path   string
	query  string
	auth   string
	body   string
}

type actionTestServer struct {
	mu       sync.Mutex
	script   []actionTestResponse
	requests []actionTestRequest
	url      string
}

// newActionTestServer serves the script in order; the last entry repeats. Every request is recorded.
func newActionTestServer(t *testing.T, script ...actionTestResponse) *actionTestServer {
	t.Helper()
	s := &actionTestServer{script: script}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, actionTestRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization"), body: string(raw)})
		idx := len(s.requests) - 1
		if idx >= len(s.script) {
			idx = len(s.script) - 1
		}
		resp := s.script[idx]
		s.mu.Unlock()
		if resp.drop {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("response writer cannot hijack")
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		for k, v := range resp.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(resp.status)
		_, _ = io.WriteString(w, resp.body)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *actionTestServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *actionTestServer) request(i int) actionTestRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[i]
}

// actionTestWaits replaces the wait of the retry loop with a recorder, so no test waits for real. The tests that use it
// do not run in parallel; the original is restored when the test ends.
func actionTestWaits(t *testing.T) *[]time.Duration {
	t.Helper()
	originalSleep, originalBase := actionSleep, actionBackoffBase
	waits := &[]time.Duration{}
	actionSleep = func(ctx context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		return ctx.Err()
	}
	actionBackoffBase = time.Second
	t.Cleanup(func() { actionSleep, actionBackoffBase = originalSleep, originalBase })
	return waits
}

type actionTestCall struct {
	method string
	run    func(c *Client) error
}

func actionTestCalls() []actionTestCall {
	body := map[string]any{"identifier": "example-action"}
	return []actionTestCall{
		{http.MethodGet, func(c *Client) error { _, err := c.GetAction(context.Background(), "example-action"); return err }},
		{http.MethodPost, func(c *Client) error { _, err := c.CreateAction(context.Background(), body); return err }},
		{http.MethodPut, func(c *Client) error {
			_, err := c.UpdateAction(context.Background(), "example-action", body)
			return err
		}},
		{http.MethodDelete, func(c *Client) error { return c.DeleteAction(context.Background(), "example-action") }},
	}
}

func actionTestOK(method string) actionTestResponse {
	if method == http.MethodDelete {
		return actionTestResponse{status: http.StatusOK, body: `{"ok":true}`}
	}
	return actionTestResponse{status: http.StatusOK, body: actionTestEnvelope}
}

func TestServerError_messageIncludesTrace(t *testing.T) {
	t.Parallel()

	err := &ServerError{
		Message: "boom",
		TraceID: "abc-123",
	}
	if got := err.Error(); got != "boom (trace_id=abc-123)" {
		t.Fatalf("Error() = %q", got)
	}
}

// TestActionRetry429: a 429 is retried for every method, with Retry-After, with x-ratelimit-reset and with no header at
// all (plan V1, port-api §6).
func TestActionRetry429(t *testing.T) {
	cases := []struct {
		name      string
		responses func(method string) []actionTestResponse
		wantWaits []time.Duration
		exact     bool
	}{
		{
			name: "Retry-After",
			responses: func(m string) []actionTestResponse {
				return []actionTestResponse{{status: 429, header: map[string]string{"Retry-After": "1"}}, actionTestOK(m)}
			},
			wantWaits: []time.Duration{time.Second}, exact: true,
		},
		{
			name: "Retry-After as an HTTP date in the past",
			responses: func(m string) []actionTestResponse {
				return []actionTestResponse{{status: 429, header: map[string]string{"Retry-After": "Mon, 02 Jan 2006 15:04:05 GMT"}}, actionTestOK(m)}
			},
			wantWaits: []time.Duration{0}, exact: true,
		},
		{
			name: "x-ratelimit-reset",
			responses: func(m string) []actionTestResponse {
				return []actionTestResponse{{status: 429, header: map[string]string{"x-ratelimit-reset": "2"}}, actionTestOK(m)}
			},
			wantWaits: []time.Duration{2 * time.Second}, exact: true,
		},
		{
			name: "no header, twice",
			responses: func(m string) []actionTestResponse {
				return []actionTestResponse{{status: 429}, {status: 429}, actionTestOK(m)}
			},
			wantWaits: []time.Duration{time.Second, 2 * time.Second},
		},
	}
	for _, call := range actionTestCalls() {
		for _, tc := range cases {
			t.Run(call.method+"/"+tc.name, func(t *testing.T) {
				waits := actionTestWaits(t)
				responses := tc.responses(call.method)
				srv := newActionTestServer(t, responses...)
				if err := call.run(NewClient(srv.url, "", "", "token")); err != nil {
					t.Fatalf("call failed: %v", err)
				}
				if srv.count() != len(responses) {
					t.Fatalf("requests = %d, want %d", srv.count(), len(responses))
				}
				if len(*waits) != len(tc.wantWaits) {
					t.Fatalf("waits = %v, want %d waits", *waits, len(tc.wantWaits))
				}
				for i, want := range tc.wantWaits {
					got := (*waits)[i]
					if tc.exact && got != want {
						t.Errorf("wait %d = %v, want %v", i, got, want)
					}
					// The backoff doubles from one second and adds at most 20% jitter.
					if !tc.exact && (got < want || got > want+want/5) {
						t.Errorf("wait %d = %v, want %v plus at most 20%% jitter", i, got, want)
					}
				}
			})
		}
	}
}

func TestActionRetry429Exhausted(t *testing.T) {
	for _, call := range actionTestCalls() {
		t.Run(call.method, func(t *testing.T) {
			waits := actionTestWaits(t)
			srv := newActionTestServer(t, actionTestResponse{status: 429, header: map[string]string{"X-Trace-Id": "trace-429"}, body: `{"ok":false,"error":"rate_limited","message":"slow down"}`})
			err := call.run(NewClient(srv.url, "", "", "token"))
			var apiErr *ActionAPIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
				t.Fatalf("error = %v, want an ActionAPIError with status 429", err)
			}
			if apiErr.TraceID != "trace-429" || !strings.Contains(apiErr.Error(), "trace_id=trace-429") || !strings.Contains(apiErr.Error(), "slow down") {
				t.Fatalf("error = %q, want Port's message and trace id", apiErr.Error())
			}
			if srv.count() != actionMaxAttempts {
				t.Fatalf("requests = %d, want %d", srv.count(), actionMaxAttempts)
			}
			if len(*waits) != actionMaxAttempts-1 {
				t.Fatalf("waits = %d, want %d", len(*waits), actionMaxAttempts-1)
			}
		})
	}
}

func TestActionRetryWaitIsCapped(t *testing.T) {
	waits := actionTestWaits(t)
	srv := newActionTestServer(t, actionTestResponse{status: 429, header: map[string]string{"Retry-After": "3600"}}, actionTestOK(http.MethodGet))
	if _, err := NewClient(srv.url, "", "", "token").GetAction(context.Background(), "example-action"); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 1 || (*waits)[0] != actionMaxWait {
		t.Fatalf("waits = %v, want one wait capped at %v", *waits, actionMaxWait)
	}
}

func TestActionRetryStopsWhenTheWaitOutlastsTheDeadline(t *testing.T) {
	waits := actionTestWaits(t)
	srv := newActionTestServer(t, actionTestResponse{status: 429, header: map[string]string{"Retry-After": "30"}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := NewClient(srv.url, "", "", "token").GetAction(ctx, "example-action")
	var apiErr *ActionAPIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
		t.Fatalf("error = %v, want the 429 error", err)
	}
	if srv.count() != 1 || len(*waits) != 0 {
		t.Fatalf("requests = %d, waits = %v, want 1 request and no wait", srv.count(), *waits)
	}
}

func TestActionRetryCancelledContext(t *testing.T) {
	srv := newActionTestServer(t, actionTestResponse{status: 429, header: map[string]string{"Retry-After": "30"}})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	started := time.Now()
	_, err := NewClient(srv.url, "", "", "token").GetAction(ctx, "example-action")
	if err == nil {
		t.Fatal("a cancelled call returned no error")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("cancelled call returned after %v, want it to stop at once", elapsed)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want 1", srv.count())
	}
}

// TestActionIdempotentRetry: GET, PUT and DELETE are retried after a 502 or a broken connection, a POST is sent once,
// and a 401 refreshes the token once.
func TestActionIdempotentRetry(t *testing.T) {
	for _, call := range actionTestCalls() {
		for _, failure := range []actionTestResponse{{status: http.StatusBadGateway}, {drop: true}} {
			name := call.method + "/502"
			if failure.drop {
				name = call.method + "/connection closed"
			}
			t.Run(name, func(t *testing.T) {
				actionTestWaits(t)
				srv := newActionTestServer(t, failure, actionTestOK(call.method))
				err := call.run(NewClient(srv.url, "", "", "token"))
				if call.method == http.MethodPost {
					if err == nil {
						t.Fatal("a POST that failed was reported as success")
					}
					if srv.count() != 1 {
						t.Fatalf("POST requests = %d, want exactly 1 (a replayed POST can create the action twice)", srv.count())
					}
					if !ActionAmbiguous(err) {
						t.Fatalf("ActionAmbiguous(%v) = false, want true after a 502 or a broken connection", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s failed: %v", call.method, err)
				}
				if srv.count() != 2 {
					t.Fatalf("requests = %d, want 2", srv.count())
				}
			})
		}
	}
}

func TestActionAmbiguous(t *testing.T) {
	t.Parallel()
	if ActionAmbiguous(nil) {
		t.Error("nil error is not ambiguous")
	}
	for status, want := range map[int]bool{400: false, 401: false, 404: false, 409: false, 422: false, 429: false, 500: true, 502: true, 503: true} {
		if got := ActionAmbiguous(&ActionAPIError{Status: status}); got != want {
			t.Errorf("ActionAmbiguous(HTTP %d) = %v, want %v", status, got, want)
		}
	}
	if ActionAmbiguous(errors.New("encoding request body")) {
		t.Error("an error that happened before the request was sent is not ambiguous")
	}
}

func TestActionTokenRefreshOn401(t *testing.T) {
	var mu sync.Mutex
	var tokens []string
	var gets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v1/auth/access_token" {
			tokens = append(tokens, "t"+string(rune('0'+len(tokens)+1)))
			_, _ = io.WriteString(w, `{"ok":true,"accessToken":"`+tokens[len(tokens)-1]+`","expiresIn":3600}`)
			return
		}
		gets++
		if r.Header.Get("Authorization") == "Bearer t1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"ok":false,"error":"unauthorized","message":"expired"}`)
			return
		}
		_, _ = io.WriteString(w, actionTestEnvelope)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "id", "secret", "")
	if _, err := c.GetAction(context.Background(), "example-action"); err != nil {
		t.Fatalf("GetAction: %v", err)
	}
	if len(tokens) != 2 || gets != 2 {
		t.Fatalf("token requests = %d, API requests = %d, want 2 and 2 (one refresh)", len(tokens), gets)
	}
}

func TestActionStaticTokenIsNotRefreshed(t *testing.T) {
	srv := newActionTestServer(t, actionTestResponse{status: http.StatusUnauthorized, body: `{"ok":false,"error":"unauthorized","message":"bad token"}`})
	_, err := NewClient(srv.url, "", "", "token").GetAction(context.Background(), "example-action")
	var apiErr *ActionAPIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("error = %v, want HTTP 401", err)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want 1", srv.count())
	}
}

func TestActionErrorsUnwrap(t *testing.T) {
	actionTestWaits(t)
	srv := newActionTestServer(t, actionTestResponse{status: http.StatusNotFound, body: `{"ok":false,"error":"not_found","message":"nope"}`})
	c := NewClient(srv.url, "", "", "token")
	if _, err := c.GetAction(context.Background(), "example-action"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 = %v, want ErrNotFound", err)
	}
	if err := c.DeleteAction(context.Background(), "example-action"); err != nil {
		t.Fatalf("DeleteAction on 404 = %v, want nil", err)
	}
	conflict := newActionTestServer(t, actionTestResponse{status: http.StatusConflict, body: `{"ok":false,"error":"conflict","message":"exists"}`})
	if _, err := NewClient(conflict.url, "", "", "token").CreateAction(context.Background(), map[string]any{"identifier": "x"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("409 = %v, want ErrConflict", err)
	}
}

func TestActionRequestShape(t *testing.T) {
	srv := newActionTestServer(t, actionTestOK(http.MethodPut))
	c := NewClient(srv.url, "", "", "token")
	if _, err := c.UpdateAction(context.Background(), "a/b c", map[string]any{"identifier": "a/b c"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAction(context.Background(), map[string]any{"identifier": "x"}); err != nil {
		t.Fatal(err)
	}
	put, post := srv.request(0), srv.request(1)
	if put.method != http.MethodPut || put.path != "/v1/actions/a/b c" || put.auth != "Bearer token" {
		t.Errorf("PUT = %+v, want the escaped identifier in the path and the bearer token", put)
	}
	if post.method != http.MethodPost || post.path != "/v1/actions" || post.query != "" {
		t.Errorf("POST = %+v, want /v1/actions without a query (no upsert)", post)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(post.body), &sent); err != nil || sent["identifier"] != "x" {
		t.Errorf("POST body = %q", post.body)
	}
}

func TestActionResponseEnvelope(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body    string
		wantErr bool
	}{
		"full":                 {body: actionTestEnvelope},
		"extra keys ignored":   {body: `{"ok":true,"action":{"identifier":"x","id":"x","createdAt":"2026-01-01T00:00:00.000Z","trigger":{},"extra":1}}`},
		"empty body":           {body: "", wantErr: true},
		"not json":             {body: "<html>", wantErr: true},
		"ok false":             {body: `{"ok":false,"action":{"identifier":"x"}}`, wantErr: true},
		"no action":            {body: `{"ok":true}`, wantErr: true},
		"action without an id": {body: `{"ok":true,"action":{"title":"x"}}`, wantErr: true},
		"action instead of ok": {body: `{"action":{"identifier":"x"}}`, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			action, err := decodeActionEnvelope([]byte(tc.body))
			if tc.wantErr {
				if !errors.Is(err, ErrActionResponseIncomplete) {
					t.Fatalf("error = %v, want ErrActionResponseIncomplete", err)
				}
				return
			}
			if err != nil || action.Identifier == "" {
				t.Fatalf("decode = %+v, %v", action, err)
			}
		})
	}
}

func TestActionListFilterQuery(t *testing.T) {
	t.Parallel()
	published := true
	f := ActionListFilter{
		ActionIdentifiers: []string{"a", "b"}, BlueprintIdentifiers: []string{"bp"}, Operations: []string{"DAY-2"},
		Published: &published, TriggerType: "automation", TriggerEvents: []string{"RUN_CREATED"},
		TriggerEventActionIdentifiers: []string{"c"}, Version: "v2",
	}
	want := "action_identifier=a&action_identifier=b&blueprint_identifier=bp&operation=DAY-2&published=true&trigger_event=RUN_CREATED&trigger_event_action_identifier=c&trigger_type=automation&version=v2"
	if got := f.query(); got != want {
		t.Fatalf("query = %q, want %q", got, want)
	}
	if got := (ActionListFilter{}).query(); got != "" {
		t.Fatalf("empty filter query = %q, want nothing", got)
	}
}

func TestActionListActions(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body    string
		want    int
		wantErr error
	}{
		"two":          {body: `{"ok":true,"actions":[{"identifier":"a"},{"identifier":"b"}]}`, want: 2},
		"none":         {body: `{"ok":true,"actions":[]}`, want: 0},
		"continuation": {body: `{"ok":true,"actions":[{"identifier":"a"}],"next":"abc"}`, wantErr: ErrActionListContinuation},
		"cursor":       {body: `{"ok":true,"actions":[{"identifier":"a"}],"cursor":"abc"}`, wantErr: ErrActionListContinuation},
		"no actions":   {body: `{"ok":true}`, wantErr: ErrActionResponseIncomplete},
		"not ok":       {body: `{"ok":false,"actions":[]}`, wantErr: ErrActionResponseIncomplete},
		"not json":     {body: `nope`, wantErr: ErrActionResponseIncomplete},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := newActionTestServer(t, actionTestResponse{status: 200, body: tc.body})
			actions, err := NewClient(srv.url, "", "", "token").ListActions(context.Background(), ActionListFilter{Version: "v2"})
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(actions) != tc.want {
				t.Fatalf("actions = %d, error = %v, want %d", len(actions), err, tc.want)
			}
			if got := srv.request(0).query; got != "version=v2" {
				t.Fatalf("query = %q", got)
			}
		})
	}
}
