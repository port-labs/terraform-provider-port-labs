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
	"sync/atomic"
	"testing"
	"time"
)

type testIntegrationCall struct {
	Method string
	Path   string // escaped
	Query  string
	Body   string
}

type testIntegrationServer struct {
	mu    sync.Mutex
	calls []testIntegrationCall
	// answer returns the status, headers and body of the n-th call (1-based) of a method.
	answer func(method string, n int) (int, map[string]string, string)
	counts map[string]int
}

func (s *testIntegrationServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls = append(s.calls, testIntegrationCall{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(raw)})
	if s.counts == nil {
		s.counts = map[string]int{}
	}
	s.counts[r.Method]++
	n := s.counts[r.Method]
	s.mu.Unlock()
	status, headers, body := s.answer(r.Method, n)
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (s *testIntegrationServer) log() []testIntegrationCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]testIntegrationCall(nil), s.calls...)
}

func testIntegrationClient(t *testing.T, answer func(method string, n int) (int, map[string]string, string)) (*Client, *testIntegrationServer, *[]time.Duration) {
	t.Helper()
	server := &testIntegrationServer{answer: answer}
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var sleeps []time.Duration
	oldSleep, oldBase := integrationRetrySleep, integrationRetryBaseDelay
	integrationRetrySleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		sleeps = append(sleeps, d)
		mu.Unlock()
		return ctx.Err()
	}
	integrationRetryBaseDelay = 3 * time.Second
	t.Cleanup(func() { integrationRetrySleep, integrationRetryBaseDelay = oldSleep, oldBase })
	return NewClient(srv.URL, "", "", "test-token"), server, &sleeps
}

const testIntegrationBody = `{"ok":true,"integration":{"installationId":"example-integration","installationAppType":"kafka","installationType":"OnPrem","title":"Example","version":"1.0.0","pinnedVersion":null,"spec":{"appSpec":{"n":1.0,"big":12345678901234567890}},"config":{"resources":[]},"changelogDestination":{"type":"WEBHOOK","url":"https://example.com/hook","agent":true},"statusInfo":{"integrationStatus":{"status":"Running","message":"ok"}}}}`

func TestIntegrationClient_CreateRequest(t *testing.T) {
	for _, status := range []int{http.StatusCreated, http.StatusAccepted, http.StatusOK} {
		client, server, _ := testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
			return status, nil, `{"ok":true}`
		})
		got, err := client.CreateIntegration(context.Background(), map[string]any{"installationId": "example-integration", "installationAppType": "kafka"})
		if err != nil {
			t.Fatal(err)
		}
		if got != status {
			t.Fatalf("status: got %d, want %d", got, status)
		}
		calls := server.log()
		if len(calls) != 1 || calls[0].Method != http.MethodPost || calls[0].Path != "/v1/integration" {
			t.Fatalf("calls: %+v", calls)
		}
		if calls[0].Query != "upsert=false" {
			t.Fatalf("query: %q", calls[0].Query)
		}
		if calls[0].Body != `{"installationAppType":"kafka","installationId":"example-integration"}` {
			t.Fatalf("body: %s", calls[0].Body)
		}
	}
}

func TestIntegrationClient_Retry429(t *testing.T) {
	methods := map[string]func(*Client) error{
		http.MethodGet: func(c *Client) error {
			_, err := c.GetIntegration(context.Background(), "example-integration")
			return err
		},
		http.MethodPatch: func(c *Client) error {
			_, err := c.PatchIntegration(context.Background(), "example-integration", map[string]any{"title": "t"})
			return err
		},
		http.MethodDelete: func(c *Client) error {
			_, err := c.DeleteIntegration(context.Background(), "example-integration")
			return err
		},
		http.MethodPost: func(c *Client) error {
			_, err := c.CreateIntegration(context.Background(), map[string]any{"installationId": "example-integration"})
			return err
		},
	}
	headers := []struct {
		name   string
		header map[string]string
		want   time.Duration
	}{
		{"Retry-After", map[string]string{"Retry-After": "1"}, time.Second},
		{"x-ratelimit-reset", map[string]string{"x-ratelimit-reset": "2"}, 2 * time.Second},
		{"no header", nil, 3 * time.Second},
	}
	for method, call := range methods {
		for _, h := range headers {
			client, server, sleeps := testIntegrationClient(t, func(m string, n int) (int, map[string]string, string) {
				if n == 1 {
					return http.StatusTooManyRequests, h.header, `{"ok":false,"error":"rate_limited","message":"slow down"}`
				}
				return http.StatusOK, nil, testIntegrationBody
			})
			if err := call(client); err != nil {
				t.Fatalf("%s %s: %v", method, h.name, err)
			}
			if len(*sleeps) != 1 || (*sleeps)[0] != h.want {
				t.Fatalf("%s %s: sleeps %v, want [%v]", method, h.name, *sleeps, h.want)
			}
			calls := server.log()
			if len(calls) != 2 || calls[0].Body != calls[1].Body {
				t.Fatalf("%s %s: the body must be identical on every attempt: %+v", method, h.name, calls)
			}
		}
	}

	t.Run("gives up after six attempts", func(t *testing.T) {
		client, server, sleeps := testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
			return http.StatusTooManyRequests, nil, `{}`
		})
		_, err := client.GetIntegration(context.Background(), "example-integration")
		var apiErr *IntegrationAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 {
			t.Fatalf("error: %v", err)
		}
		if len(server.log()) != 6 || len(*sleeps) != 5 {
			t.Fatalf("attempts %d sleeps %v", len(server.log()), *sleeps)
		}
		if (*sleeps)[0] != 3*time.Second || (*sleeps)[1] != 6*time.Second || (*sleeps)[2] != 12*time.Second {
			t.Fatalf("backoff: %v", *sleeps)
		}
	})

	t.Run("a cancelled context stops the wait", func(t *testing.T) {
		client, _, _ := testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
			return http.StatusTooManyRequests, nil, `{}`
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := client.GetIntegration(ctx, "example-integration"); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestIntegrationClient_ServerErrorRetryGuard(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		call := func(c *Client) error {
			switch method {
			case http.MethodGet:
				_, err := c.GetIntegration(context.Background(), "example-integration")
				return err
			case http.MethodPatch:
				_, err := c.PatchIntegration(context.Background(), "example-integration", map[string]any{"title": "t"})
				return err
			}
			_, err := c.DeleteIntegration(context.Background(), "example-integration")
			return err
		}
		client, server, _ := testIntegrationClient(t, func(m string, n int) (int, map[string]string, string) {
			if n == 1 {
				return http.StatusServiceUnavailable, nil, `{"ok":false,"message":"down"}`
			}
			return http.StatusOK, nil, testIntegrationBody
		})
		if err := call(client); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if len(server.log()) != 2 {
			t.Fatalf("%s: %d requests", method, len(server.log()))
		}
		client, server, _ = testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
			return http.StatusInternalServerError, nil, `{"ok":false,"message":"boom"}`
		})
		err := call(client)
		var apiErr *IntegrationAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 || len(server.log()) != 3 {
			t.Fatalf("%s: error %v after %d attempts", method, err, len(server.log()))
		}
	}

	t.Run("a POST is sent once", func(t *testing.T) {
		client, server, _ := testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
			return http.StatusInternalServerError, nil, `{"ok":false,"message":"boom"}`
		})
		_, err := client.CreateIntegration(context.Background(), map[string]any{"installationId": "example-integration"})
		var apiErr *IntegrationAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
			t.Fatalf("error: %v", err)
		}
		if len(server.log()) != 1 {
			t.Fatalf("a POST must be sent once, got %d", len(server.log()))
		}
	})

	t.Run("a transport error on a POST is not repeated", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("no hijacker")
			}
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
		}))
		t.Cleanup(srv.Close)
		client := NewClient(srv.URL, "", "", "test-token")
		if _, err := client.CreateIntegration(context.Background(), map[string]any{"installationId": "x"}); err == nil {
			t.Fatal("expected an error")
		}
		if hits.Load() != 1 {
			t.Fatalf("hits: %d", hits.Load())
		}
	})
}

func TestIntegrationClient_Errors(t *testing.T) {
	client, _, _ := testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
		return http.StatusNotFound, nil, `{"ok":false,"error":"not_found","message":"no such integration"}`
	})
	_, err := client.GetIntegration(context.Background(), "example-integration")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 must match ErrNotFound: %v", err)
	}

	client, _, _ = testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
		return http.StatusUnprocessableEntity, map[string]string{"X-Trace-Id": "t"}, `{"ok":false,"error":"x","message":"m","details":{"path":"/title"}}`
	})
	_, err = client.PatchIntegration(context.Background(), "example-integration", map[string]any{"title": "t"})
	var apiErr *IntegrationAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error: %v", err)
	}
	if apiErr.StatusCode != 422 || apiErr.Message != "m" || apiErr.TraceID != "t" || apiErr.DetailsPath != "/title" || apiErr.Code != "x" {
		t.Fatalf("api error: %+v", apiErr)
	}

	client, _, _ = testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
		return http.StatusBadRequest, nil, "<html>bad gateway</html>"
	})
	_, err = client.PatchIntegration(context.Background(), "example-integration", map[string]any{"title": "t"})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || !strings.Contains(err.Error(), "400") {
		t.Fatalf("an unreadable body keeps the status: %v", err)
	}

	client, _, _ = testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
		return http.StatusConflict, nil, `{"ok":false,"message":"exists"}`
	})
	_, err = client.CreateIntegration(context.Background(), map[string]any{"installationId": "x"})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("409 must match ErrConflict: %v", err)
	}
}

func TestIntegrationClient_TokenRefreshOn401(t *testing.T) {
	var mu sync.Mutex
	var tokens, requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v1/auth/access_token" {
			tokens++
			_, _ = w.Write([]byte(`{"ok":true,"accessToken":"token","expiresIn":3600}`))
			return
		}
		requests++
		if requests == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"message":"expired"}`))
			return
		}
		_, _ = w.Write([]byte(testIntegrationBody))
	}))
	t.Cleanup(srv.Close)
	client := NewClient(srv.URL, "id", "secret", "")
	if _, err := client.GetIntegration(context.Background(), "example-integration"); err != nil {
		t.Fatal(err)
	}
	if tokens != 2 || requests != 2 {
		t.Fatalf("tokens %d requests %d", tokens, requests)
	}
}

func TestIntegrationClient_Decode(t *testing.T) {
	got, err := decodeIntegration([]byte(testIntegrationBody), "example-integration")
	if err != nil {
		t.Fatal(err)
	}
	if got.InstallationID != "example-integration" || *got.InstallationAppType != "kafka" || *got.Title != "Example" || got.PinnedVersion != nil {
		t.Fatalf("decoded: %+v", got)
	}
	if *got.Status != "Running" || *got.StatusMessage != "ok" {
		t.Fatalf("status: %v %v", got.Status, got.StatusMessage)
	}
	raw, _ := json.Marshal(got.Spec)
	if string(raw) != `{"appSpec":{"big":12345678901234567890,"n":1.0}}` {
		t.Fatalf("numbers must stay exact: %s", raw)
	}
	if got.ChangelogDestination.Empty() || *got.ChangelogDestination.Type != "WEBHOOK" || !*got.ChangelogDestination.Agent {
		t.Fatalf("changelog destination: %+v", got.ChangelogDestination)
	}

	minimal, err := decodeIntegration([]byte(`{"ok":true,"integration":{"installationId":"a"}}`), "a")
	if err != nil {
		t.Fatal(err)
	}
	if minimal.InstallationAppType != nil || minimal.Title != nil || minimal.Spec != nil || minimal.Config != nil || minimal.Status != nil || !minimal.ChangelogDestination.Empty() {
		t.Fatalf("absent fields must stay nil: %+v", minimal)
	}
	for _, body := range []string{
		`{"integration":{"installationId":"a","spec":null,"config":null,"statusInfo":null,"changelogDestination":null}}`,
		`{"integration":{"installationId":"a","spec":{},"config":{},"statusInfo":{},"changelogDestination":{}}}`,
	} {
		got, err := decodeIntegration([]byte(body), "a")
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != nil || !got.ChangelogDestination.Empty() {
			t.Fatalf("empty containers: %+v", got)
		}
	}
	empty, _ := decodeIntegration([]byte(`{"integration":{"installationId":"a","spec":{},"config":null}}`), "a")
	if empty.Spec == nil || len(empty.Spec) != 0 || empty.Config != nil {
		t.Fatalf("{} is an empty document, null is none: %+v", empty)
	}

	for name, body := range map[string]string{
		"no integration":  `{"ok":true}`,
		"null":            `{"ok":true,"integration":null}`,
		"not json":        "<html>",
		"another id":      `{"integration":{"installationId":"other"}}`,
		"no id":           `{"integration":{"title":"t"}}`,
		"spec not object": `{"integration":{"installationId":"a","spec":"x"}}`,
	} {
		_, err := decodeIntegration([]byte(body), "a")
		if !errors.Is(err, ErrIntegrationResponse) {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(err.Error(), "a") {
			t.Fatalf("%s: the error must name the id: %v", name, err)
		}
	}
}

func TestIntegrationClient_PathEscaping(t *testing.T) {
	client, server, _ := testIntegrationClient(t, func(string, int) (int, map[string]string, string) {
		return http.StatusOK, nil, `{"ok":true,"integration":{"installationId":"a b/c"}}`
	})
	if _, err := client.GetIntegration(context.Background(), "a b/c"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.PatchIntegration(context.Background(), "a b/c", map[string]any{"title": "t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.DeleteIntegration(context.Background(), "a b/c"); err != nil {
		t.Fatal(err)
	}
	for _, call := range server.log() {
		if call.Path != "/v1/integration/a%20b%2Fc" {
			t.Fatalf("path: %s", call.Path)
		}
	}
	if server.log()[0].Query != "" {
		t.Fatalf("query: %s", server.log()[0].Query)
	}
}

func TestIntegrationClient_ValidateSpec(t *testing.T) {
	full := map[string]any{"installationId": "example", "installationType": "Saas", "validationMode": "full",
		"spec": map[string]any{"integrationSpec": map[string]any{"token": "example-secret"}}, "options": map[string]any{"skipSecretExistenceCheck": true}}
	for name, tc := range map[string]struct {
		status int
		body   string
		valid  bool
		msg    string
		err    bool
	}{
		"ok":          {200, `{"ok":true}`, true, "", false},
		"not ok":      {200, `{"ok":false,"message":"bad interval"}`, false, "bad interval", false},
		"bad request": {400, `{"ok":false,"message":"invalid spec"}`, false, "invalid spec", false},
		"not found":   {404, `{"ok":false,"message":"unknown type"}`, false, "", true},
		"server":      {500, `{"ok":false}`, false, "", true},
		"no ok field": {200, `{}`, false, "", true},
	} {
		client, server, _ := testIntegrationClient(t, func(string, int) (int, map[string]string, string) { return tc.status, nil, tc.body })
		got, err := client.ValidateIntegrationSpec(context.Background(), "linear", full)
		if (err != nil) != tc.err {
			t.Fatalf("%s: error %v", name, err)
		}
		if err == nil && (got.Valid != tc.valid || got.Message != tc.msg) {
			t.Fatalf("%s: %+v", name, got)
		}
		calls := server.log()
		if len(calls) != 1 || calls[0].Method != http.MethodPost || calls[0].Path != "/v1/integration/linear/spec/validate" {
			t.Fatalf("%s: calls %+v", name, calls)
		}
		if !strings.Contains(calls[0].Body, `"validationMode":"full"`) || !strings.Contains(calls[0].Body, `"skipSecretExistenceCheck":true`) {
			t.Fatalf("%s: body %s", name, calls[0].Body)
		}
	}
}
