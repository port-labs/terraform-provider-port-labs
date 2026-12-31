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

// mcpServerTestEntityJSON is a minimal entity response of the _mcp_server blueprint.
const mcpServerTestEntityJSON = `{"ok":true,"entity":{"identifier":"example","title":"Example","properties":{"url":"https://x.example.com/mcp"}}}`

type mcpServerRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

// mcpServerTestClient starts a handler behind a client with a static token, so no auth request is made.
func mcpServerTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token")
}

// mcpServerShortRetries makes 429 backoff instant for one test (not parallel-safe, so no t.Parallel).
func mcpServerShortRetries(t *testing.T) {
	t.Helper()
	oldBase, oldCap := mcpServerRetryBase, mcpServerRetryCap
	mcpServerRetryBase, mcpServerRetryCap = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { mcpServerRetryBase, mcpServerRetryCap = oldBase, oldCap })
}

func TestMcpServerClient_Retry429(t *testing.T) {
	mcpServerShortRetries(t)

	cases := map[string]string{"with Retry-After": "0", "without any rate header": ""}
	for name, retryAfter := range cases {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			c := mcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				calls++
				n := calls
				mu.Unlock()
				if n == 1 {
					if retryAfter != "" {
						w.Header().Set("Retry-After", retryAfter)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(mcpServerTestEntityJSON))
			})
			entity, err := c.CreateMCPServer(context.Background(), map[string]any{"identifier": "example"})
			if err != nil {
				t.Fatalf("CreateMCPServer: %v", err)
			}
			if entity.Identifier != "example" {
				t.Fatalf("identifier = %q", entity.Identifier)
			}
			if calls != 2 {
				t.Fatalf("calls = %d, want 2 (one retry)", calls)
			}
		})
	}

	t.Run("bounded", func(t *testing.T) {
		calls := 0
		c := mcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := c.GetMCPServer(context.Background(), "example")
		var apiErr *MCPServerAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("error = %v, want a 429 MCPServerAPIError", err)
		}
		if calls != mcpServerMaxAttempts {
			t.Fatalf("calls = %d, want %d", calls, mcpServerMaxAttempts)
		}
	})

	t.Run("context cancel stops waiting", func(t *testing.T) {
		mcpServerRetryBase, mcpServerRetryCap = time.Hour, time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		c := mcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			cancel()
			w.WriteHeader(http.StatusTooManyRequests)
		})
		start := time.Now()
		_, err := c.GetMCPServer(ctx, "example")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("waited %s after cancel", time.Since(start))
		}
	})
}

func TestMcpServerClient_RequestShape(t *testing.T) {
	var mu sync.Mutex
	var seen []mcpServerRecordedRequest
	c := mcpServerTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, mcpServerRecordedRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: string(body)})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(mcpServerTestEntityJSON))
	})
	ctx := context.Background()

	if _, err := c.CreateMCPServer(ctx, map[string]any{"identifier": "a:b/c"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetMCPServer(ctx, "a:b/c"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PatchMCPServer(ctx, "a:b/c", map[string]any{"title": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteMCPServer(ctx, "a:b/c"); err != nil {
		t.Fatal(err)
	}

	want := []mcpServerRecordedRequest{
		{http.MethodPost, "/v1/blueprints/_mcp_server/entities", "upsert=false", `{"identifier":"a:b/c"}`},
		{http.MethodGet, "/v1/blueprints/_mcp_server/entities/a:b%2Fc", "", ""},
		{http.MethodPatch, "/v1/blueprints/_mcp_server/entities/a:b%2Fc", "", `{"title":"x"}`},
		{http.MethodDelete, "/v1/blueprints/_mcp_server/entities/a:b%2Fc", "delete_dependents=false", ""},
	}
	if len(seen) != len(want) {
		t.Fatalf("requests = %d, want %d: %+v", len(seen), len(want), seen)
	}
	for i, w := range want {
		if seen[i] != w {
			t.Errorf("request %d = %+v, want %+v", i, seen[i], w)
		}
		if seen[i].Method == http.MethodPut {
			t.Errorf("request %d is a PUT", i)
		}
	}
}

func TestMcpServerClient_TeamDecoding(t *testing.T) {
	cases := map[string][]string{
		`"x"`:       {"x"},
		`["x","y"]`: {"x", "y"},
		`[]`:        nil,
		`null`:      nil,
		`""`:        nil,
	}
	for in, want := range cases {
		var e MCPServerEntity
		if err := json.Unmarshal([]byte(`{"identifier":"a","team":`+in+`}`), &e); err != nil {
			t.Fatalf("team %s: %v", in, err)
		}
		if strings.Join(e.Team, ",") != strings.Join(want, ",") {
			t.Errorf("team %s = %v, want %v", in, []string(e.Team), want)
		}
	}
	var absent MCPServerEntity
	if err := json.Unmarshal([]byte(`{"identifier":"a"}`), &absent); err != nil || len(absent.Team) != 0 {
		t.Errorf("absent team = %v, %v", absent.Team, err)
	}
	var bad MCPServerEntity
	if err := json.Unmarshal([]byte(`{"identifier":"a","team":5}`), &bad); err == nil {
		t.Error("team 5 must not decode")
	}
}

func TestMcpServerClient_Errors(t *testing.T) {
	respond := func(status int, body string) *Client {
		return mcpServerTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Trace-Id", "trace-1")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		})
	}
	ctx := context.Background()

	if _, err := respond(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"gone"}`).GetMCPServer(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v, want ErrNotFound", err)
	}
	if _, err := respond(http.StatusConflict, `{"ok":false,"message":"exists"}`).CreateMCPServer(ctx, map[string]any{}); !errors.Is(err, ErrConflict) {
		t.Errorf("409: %v, want ErrConflict", err)
	}
	_, err := respond(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"url is bad"}`).CreateMCPServer(ctx, map[string]any{})
	var apiErr *MCPServerAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("422: %v, want MCPServerAPIError", err)
	}
	if apiErr.StatusCode != 422 || apiErr.Message != "url is bad" || apiErr.TraceID != "trace-1" {
		t.Errorf("422 error = %+v", apiErr)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		t.Error("422 must not match ErrNotFound or ErrConflict")
	}
}
