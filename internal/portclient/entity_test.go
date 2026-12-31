// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

// entityTestServer records every request it receives.
type entityTestServer struct {
	mu       sync.Mutex
	requests []entityRecordedRequest
}

type entityRecordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   map[string]any
}

func (s *entityTestServer) record(r *http.Request) entityRecordedRequest {
	rec := entityRecordedRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.Query()}
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &rec.Body)
	}
	s.mu.Lock()
	s.requests = append(s.requests, rec)
	s.mu.Unlock()
	return rec
}

func (s *entityTestServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

// newEntityTestClient returns a client for a handler and records the waits the
// client would sleep instead of sleeping.
func newEntityTestClient(t *testing.T, handler func(rec entityRecordedRequest, n int, w http.ResponseWriter)) (*Client, *entityTestServer, *[]time.Duration) {
	t.Helper()
	srv := &entityTestServer{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := srv.record(r)
		handler(rec, srv.count(), w)
	}))
	t.Cleanup(ts.Close)
	var waits []time.Duration
	previous := entitySleep
	entitySleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	t.Cleanup(func() { entitySleep = previous })
	return NewClient(ts.URL, "", "", "test-token"), srv, &waits
}

const entityTestOK = `{"ok":true,"entity":{"identifier":"e1","title":"T","team":"a","properties":{"p":1},"relations":{}}}`

func entityWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestEntityClient_WriteRequests(t *testing.T) {
	c, srv, _ := newEntityTestClient(t, func(rec entityRecordedRequest, _ int, w http.ResponseWriter) {
		if rec.Method == http.MethodPut {
			t.Errorf("unexpected PUT %s", rec.Path)
		}
		if rec.Method == http.MethodDelete {
			entityWriteJSON(w, 200, `{"ok":true}`)
			return
		}
		entityWriteJSON(w, 200, entityTestOK)
	})
	ctx := context.Background()

	if _, err := c.CreateEntity(ctx, "bp", map[string]any{"identifier": "e1", "title": "T"}, EntityWriteOptions{}); err != nil {
		t.Fatalf("CreateEntity: %v", err)
	}
	if _, err := c.CreateEntity(ctx, "bp", map[string]any{"title": "T"}, EntityWriteOptions{RunID: "run-1", CreateMissingRelatedEntities: true}); err != nil {
		t.Fatalf("CreateEntity with options: %v", err)
	}
	patch := map[string]any{"properties": map[string]any{"k": nil}}
	if _, err := c.PatchEntity(ctx, "bp", "e1", patch, EntityWriteOptions{}); err != nil {
		t.Fatalf("PatchEntity: %v", err)
	}
	if _, err := c.PatchEntity(ctx, "bp", "e1", map[string]any{"title": "N"}, EntityWriteOptions{RunID: "run-2", CreateMissingRelatedEntities: true}); err != nil {
		t.Fatalf("PatchEntity with options: %v", err)
	}
	if err := c.DeleteEntity(ctx, "bp", "e1", ""); err != nil {
		t.Fatalf("DeleteEntity: %v", err)
	}
	if err := c.DeleteEntity(ctx, "bp", "e1", "run-3"); err != nil {
		t.Fatalf("DeleteEntity with run: %v", err)
	}

	got := srv.requests
	if len(got) != 6 {
		t.Fatalf("requests = %d, want 6", len(got))
	}
	for i, want := range []struct {
		method, upsert, createMissing, runID, deleteDependents string
	}{
		{"POST", "false", "", "", ""},
		{"POST", "false", "true", "run-1", ""},
		{"PATCH", "", "", "", ""},
		{"PATCH", "", "true", "run-2", ""},
		{"DELETE", "", "", "", "false"},
		{"DELETE", "", "", "run-3", "false"},
	} {
		r := got[i]
		if r.Method != want.method {
			t.Errorf("request %d method = %s, want %s", i, r.Method, want.method)
		}
		for name, value := range map[string]string{"upsert": want.upsert, "create_missing_related_entities": want.createMissing, "run_id": want.runID, "delete_dependents": want.deleteDependents} {
			if value == "" {
				if _, present := r.Query[name]; present {
					t.Errorf("request %d carries %s, want it absent", i, name)
				}
			} else if r.Query.Get(name) != value {
				t.Errorf("request %d %s = %v, want %s", i, name, r.Query[name], value)
			}
		}
		if _, present := r.Query["merge"]; present {
			t.Errorf("request %d carries merge", i)
		}
	}
	if len(got[2].Body) != 1 || got[2].Body["properties"] == nil {
		t.Errorf("PATCH body = %v, want exactly the given fields", got[2].Body)
	}
	if got[0].Body["identifier"] != "e1" || got[1].Body["identifier"] != nil {
		t.Errorf("POST bodies = %v, %v", got[0].Body, got[1].Body)
	}
}

func TestEntityClient_PathEscaping(t *testing.T) {
	c, srv, _ := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) {
		entityWriteJSON(w, 200, entityTestOK)
	})
	if _, err := c.GetEntity(context.Background(), "a:b", "x/y:z=1"); err != nil {
		t.Fatalf("GetEntity: %v", err)
	}
	if got, want := srv.requests[0].Path, "/v1/blueprints/a:b/entities/x%2Fy:z=1"; got != want {
		t.Errorf("escaped path = %q, want %q", got, want)
	}
}

func TestEntityClient_Retry429(t *testing.T) {
	epochReset := strconv.FormatInt(time.Now().Add(30*time.Second).Unix(), 10)
	for _, tc := range []struct {
		name    string
		header  http.Header
		minWait time.Duration
		maxWait time.Duration
	}{
		{"retry after", http.Header{"Retry-After": {"1"}}, time.Second, time.Second},
		{"reset seconds", http.Header{"X-Ratelimit-Reset": {"2"}}, 2 * time.Second, 2 * time.Second},
		{"reset epoch", http.Header{"X-Ratelimit-Reset": {epochReset}}, 25 * time.Second, 31 * time.Second},
		{"no headers", http.Header{}, entityBackoffBase, entityBackoffBase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, waits := newEntityTestClient(t, func(_ entityRecordedRequest, n int, w http.ResponseWriter) {
				if n == 1 {
					for k, v := range tc.header {
						w.Header()[k] = v
					}
					entityWriteJSON(w, 429, `{"ok":false,"message":"slow down"}`)
					return
				}
				entityWriteJSON(w, 201, entityTestOK)
			})
			// A POST is rejected before processing on a 429, so it is replayed too.
			if _, err := c.CreateEntity(context.Background(), "bp", map[string]any{"identifier": "e1"}, EntityWriteOptions{}); err != nil {
				t.Fatalf("CreateEntity: %v", err)
			}
			if srv.count() != 2 || len(*waits) != 1 {
				t.Fatalf("requests = %d, waits = %v", srv.count(), *waits)
			}
			if w := (*waits)[0]; w < tc.minWait || w > tc.maxWait {
				t.Errorf("wait = %s, want between %s and %s", w, tc.minWait, tc.maxWait)
			}
		})
	}

	t.Run("bounded", func(t *testing.T) {
		c, srv, waits := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) {
			entityWriteJSON(w, 429, `{"ok":false,"message":"slow down"}`)
		})
		_, err := c.GetEntity(context.Background(), "bp", "e1")
		var apiErr *EntityAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 {
			t.Fatalf("err = %v, want a 429 EntityAPIError", err)
		}
		if srv.count() != entityMaxThrottleAttempts || len(*waits) != entityMaxThrottleAttempts-1 {
			t.Errorf("requests = %d, waits = %d, want %d and %d", srv.count(), len(*waits), entityMaxThrottleAttempts, entityMaxThrottleAttempts-1)
		}
		if EntityOutcomeUncertain(err) {
			t.Error("an exhausted 429 was not applied")
		}
	})

	t.Run("waits are capped", func(t *testing.T) {
		if got := entityThrottleWait(http.Header{"Retry-After": {"86400"}}, time.Now(), 1); got != entityMaxWait {
			t.Errorf("wait = %s, want %s", got, entityMaxWait)
		}
		if got := entityBackoff(10); got != entityMaxBackoff {
			t.Errorf("backoff = %s, want %s", got, entityMaxBackoff)
		}
	})
}

// entityHijack answers a request by writing raw bytes and closing the connection.
func entityHijack(w http.ResponseWriter, raw string) {
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	_, _ = buf.WriteString(raw)
	_ = buf.Flush()
	_ = conn.Close()
}

func TestEntityClient_NoCreateReplayOn5xx(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		handle func(w http.ResponseWriter)
	}{
		{"500", 500, func(w http.ResponseWriter) { entityWriteJSON(w, 500, `{"message":"boom"}`) }},
		{"502", 502, func(w http.ResponseWriter) { entityWriteJSON(w, 502, "bad gateway") }},
		{"transport error", 0, func(w http.ResponseWriter) { entityHijack(w, "") }},
		{"500 with unreadable body", 500, func(w http.ResponseWriter) {
			entityHijack(w, "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 64\r\n\r\n{")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, waits := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) { tc.handle(w) })
			_, err := c.CreateEntity(context.Background(), "bp", map[string]any{"identifier": "e1"}, EntityWriteOptions{})
			if err == nil {
				t.Fatal("CreateEntity succeeded")
			}
			if srv.count() != 1 || len(*waits) != 0 {
				t.Fatalf("POST requests = %d, waits = %v, want one request and no wait", srv.count(), *waits)
			}
			if !EntityOutcomeUncertain(err) {
				t.Errorf("err = %v, want an uncertain outcome", err)
			}
			if tc.status != 0 {
				var apiErr *EntityAPIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status {
					t.Errorf("err = %v, want the %d status kept", err, tc.status)
				}
			}
		})
	}

	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		t.Run(method+" is retried", func(t *testing.T) {
			c, srv, waits := newEntityTestClient(t, func(_ entityRecordedRequest, n int, w http.ResponseWriter) {
				if n == 1 {
					entityWriteJSON(w, 503, `{"message":"unavailable"}`)
					return
				}
				entityWriteJSON(w, 200, entityTestOK)
			})
			ctx := context.Background()
			var err error
			switch method {
			case http.MethodGet:
				_, err = c.GetEntity(ctx, "bp", "e1")
			case http.MethodPatch:
				_, err = c.PatchEntity(ctx, "bp", "e1", map[string]any{"title": "x"}, EntityWriteOptions{})
			default:
				err = c.DeleteEntity(ctx, "bp", "e1", "")
			}
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			if srv.count() != 2 || len(*waits) != 1 {
				t.Errorf("requests = %d, waits = %v, want 2 and 1", srv.count(), *waits)
			}
		})
	}

	t.Run("5xx retries are bounded", func(t *testing.T) {
		c, srv, _ := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) {
			entityWriteJSON(w, 500, `{"message":"boom"}`)
		})
		if _, err := c.GetEntity(context.Background(), "bp", "e1"); err == nil || srv.count() != entityMaxServerAttempts {
			t.Errorf("err = %v, requests = %d, want an error after %d", err, srv.count(), entityMaxServerAttempts)
		}
	})
}

func TestEntityClient_ErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status   int
		sentinel error
	}{{404, ErrNotFound}, {409, ErrConflict}, {422, nil}} {
		c, _, _ := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) {
			w.Header().Set("X-Trace-Id", "trace-1")
			entityWriteJSON(w, tc.status, `{"ok":false,"error":"code","message":"detail"}`)
		})
		_, err := c.GetEntity(context.Background(), "bp", "e1")
		var apiErr *EntityAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status || apiErr.TraceID != "trace-1" || apiErr.Message != "detail" {
			t.Fatalf("status %d: err = %#v", tc.status, err)
		}
		if tc.sentinel != nil && !errors.Is(err, tc.sentinel) {
			t.Errorf("status %d: err does not wrap %v", tc.status, tc.sentinel)
		}
		if EntityOutcomeUncertain(err) {
			t.Errorf("status %d is a definite rejection", tc.status)
		}
	}
}

func TestEntityClient_UnusableWriteResponse(t *testing.T) {
	for name, body := range map[string]string{"not json": "<html>", "no entity": `{"ok":true}`, "no identifier": `{"ok":true,"entity":{}}`} {
		c, _, _ := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) {
			entityWriteJSON(w, 201, body)
		})
		_, err := c.CreateEntity(context.Background(), "bp", map[string]any{"identifier": "e1"}, EntityWriteOptions{})
		var unusable *EntityUnusableResponseError
		if !errors.As(err, &unusable) || !EntityOutcomeUncertain(err) {
			t.Errorf("%s: err = %v, want an unusable response", name, err)
		}
	}
}

func TestEntityClient_DecodeTeamAndStrings(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		team       []string
	}{
		{"string", `{"identifier":"e","team":"a"}`, []string{"a"}},
		{"list", `{"identifier":"e","team":["a","b"]}`, []string{"a", "b"}},
		{"empty list", `{"identifier":"e","team":[]}`, []string{}},
		{"null", `{"identifier":"e","team":null}`, nil},
		{"absent", `{"identifier":"e"}`, nil},
	} {
		var e Entity
		if err := json.Unmarshal([]byte(tc.body), &e); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(e.Team) != len(tc.team) || (tc.team != nil && e.Team == nil) {
			t.Errorf("%s: team = %#v, want %#v", tc.name, e.Team, tc.team)
		}
		for i := range tc.team {
			if e.Team[i] != tc.team[i] {
				t.Errorf("%s: team = %#v, want %#v", tc.name, e.Team, tc.team)
			}
		}
	}

	for _, tc := range []struct {
		name, body string
		want       *string
	}{
		{"absent", `{"identifier":"e"}`, nil},
		{"null", `{"identifier":"e","title":null,"icon":null}`, nil},
		{"empty", `{"identifier":"e","title":"","icon":""}`, new(string)},
		{"value", `{"identifier":"e","title":"T","icon":"T"}`, func() *string { s := "T"; return &s }()},
	} {
		var e Entity
		if err := json.Unmarshal([]byte(tc.body), &e); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, got := range []*string{e.Title, e.Icon} {
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	}

	var bad Entity
	if err := json.Unmarshal([]byte(`{"identifier":"e","team":5}`), &bad); err == nil {
		t.Error("a numeric team was accepted")
	}
}

func TestEntityClient_ListEntities(t *testing.T) {
	c, srv, _ := newEntityTestClient(t, func(_ entityRecordedRequest, _ int, w http.ResponseWriter) {
		entityWriteJSON(w, 200, `{"ok":true,"entities":[{"identifier":"a","properties":{"n":1.50}},null,{"identifier":"b"}]}`)
	})
	got, err := c.ListEntities(context.Background(), "bp")
	if err != nil {
		t.Fatalf("ListEntities: %v", err)
	}
	if len(got) != 3 || got[0] == nil || got[1] != nil || got[2] == nil {
		t.Fatalf("entities = %#v", got)
	}
	if string(got[0].Properties["n"]) != "1.50" {
		t.Errorf("number = %s, want the original text", got[0].Properties["n"])
	}
	if srv.count() != 1 || srv.requests[0].Path != "/v1/blueprints/bp/entities" {
		t.Errorf("requests = %v", srv.requests)
	}
}
