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

// aiSkillTestEntityJSON is a minimal entity response of the _ai_skill blueprint.
const aiSkillTestEntityJSON = `{"ok":true,"entity":{"identifier":"example","title":"Example","properties":{"name":"example","description":"An example skill"}}}`

type aiSkillRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

// aiSkillTestClient starts a handler behind a client with a static token, so no auth request is made.
func aiSkillTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token")
}

// aiSkillShortRetries makes 429 backoff instant for one test (not parallel-safe, so no t.Parallel).
func aiSkillShortRetries(t *testing.T) {
	t.Helper()
	oldBase, oldCap := aiSkillRetryBase, aiSkillRetryCap
	aiSkillRetryBase, aiSkillRetryCap = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { aiSkillRetryBase, aiSkillRetryCap = oldBase, oldCap })
}

func TestAiSkillClient_Retry429(t *testing.T) {
	aiSkillShortRetries(t)

	cases := map[string]string{"with Retry-After": "0", "without any rate header": ""}
	for name, retryAfter := range cases {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			c := aiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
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
				_, _ = w.Write([]byte(aiSkillTestEntityJSON))
			})
			entity, err := c.CreateAISkill(context.Background(), map[string]any{"identifier": "example"})
			if err != nil {
				t.Fatalf("CreateAISkill: %v", err)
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
		c := aiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := c.GetAISkill(context.Background(), "example")
		var apiErr *AISkillAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("error = %v, want a 429 AISkillAPIError", err)
		}
		if calls != aiSkillMaxAttempts {
			t.Fatalf("calls = %d, want %d", calls, aiSkillMaxAttempts)
		}
	})

	t.Run("context cancel stops waiting", func(t *testing.T) {
		aiSkillRetryBase, aiSkillRetryCap = time.Hour, time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		c := aiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			cancel()
			w.WriteHeader(http.StatusTooManyRequests)
		})
		start := time.Now()
		_, err := c.GetAISkill(ctx, "example")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("waited %s after cancel", time.Since(start))
		}
	})

	t.Run("a 5xx is never re-sent", func(t *testing.T) {
		calls := 0
		c := aiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusInternalServerError)
		})
		if _, err := c.CreateAISkill(context.Background(), map[string]any{"identifier": "example"}); err == nil {
			t.Fatal("want an error")
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want exactly 1", calls)
		}
	})
}

func TestAiSkillClient_RequestShape(t *testing.T) {
	var mu sync.Mutex
	var seen []aiSkillRecordedRequest
	c := aiSkillTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, aiSkillRecordedRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: string(body)})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(aiSkillTestEntityJSON))
	})
	ctx := context.Background()

	if _, err := c.CreateAISkill(ctx, map[string]any{"identifier": "a:b/c"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetAISkill(ctx, "a:b/c"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PatchAISkill(ctx, "a:b/c", map[string]any{"title": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteAISkill(ctx, "a:b/c"); err != nil {
		t.Fatal(err)
	}

	want := []aiSkillRecordedRequest{
		{http.MethodPost, "/v1/blueprints/_ai_skill/entities", "upsert=false", `{"identifier":"a:b/c"}`},
		{http.MethodGet, "/v1/blueprints/_ai_skill/entities/a:b%2Fc", "", ""},
		{http.MethodPatch, "/v1/blueprints/_ai_skill/entities/a:b%2Fc", "", `{"title":"x"}`},
		{http.MethodDelete, "/v1/blueprints/_ai_skill/entities/a:b%2Fc", "delete_dependents=false", ""},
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
		if !strings.HasPrefix(seen[i].Path, "/v1/blueprints/_ai_skill/entities") {
			t.Errorf("request %d path %s is outside the _ai_skill entities", i, seen[i].Path)
		}
	}
}

func TestAiSkillClient_TeamDecoding(t *testing.T) {
	cases := map[string][]string{
		`"x"`:       {"x"},
		`["x","y"]`: {"x", "y"},
		`[]`:        nil,
		`null`:      nil,
		`""`:        nil,
	}
	for in, want := range cases {
		var e AISkillEntity
		if err := json.Unmarshal([]byte(`{"identifier":"a","team":`+in+`}`), &e); err != nil {
			t.Fatalf("team %s: %v", in, err)
		}
		if strings.Join(e.Team, ",") != strings.Join(want, ",") {
			t.Errorf("team %s = %v, want %v", in, []string(e.Team), want)
		}
	}
	var absent AISkillEntity
	if err := json.Unmarshal([]byte(`{"identifier":"a"}`), &absent); err != nil || len(absent.Team) != 0 {
		t.Errorf("absent team = %v, %v", absent.Team, err)
	}
	var bad AISkillEntity
	if err := json.Unmarshal([]byte(`{"identifier":"a","team":5}`), &bad); err == nil {
		t.Error("team 5 must not decode")
	}
}

func TestAiSkillClient_Errors(t *testing.T) {
	respond := func(status int, body string) *Client {
		return aiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Trace-Id", "trace-1")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		})
	}
	ctx := context.Background()

	if _, err := respond(http.StatusNotFound, `{"ok":false,"error":"not_found","message":"gone"}`).GetAISkill(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v, want ErrNotFound", err)
	}
	if _, err := respond(http.StatusConflict, `{"ok":false,"message":"exists"}`).CreateAISkill(ctx, map[string]any{}); !errors.Is(err, ErrConflict) {
		t.Errorf("409: %v, want ErrConflict", err)
	}
	_, err := respond(http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"compatibility is bad"}`).CreateAISkill(ctx, map[string]any{})
	var apiErr *AISkillAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("422: %v, want AISkillAPIError", err)
	}
	if apiErr.StatusCode != 422 || apiErr.Message != "compatibility is bad" || apiErr.TraceID != "trace-1" {
		t.Errorf("422 error = %+v", apiErr)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		t.Error("422 must not match ErrNotFound or ErrConflict")
	}
}

func TestAiSkillClient_ManagedPropertiesOnly(t *testing.T) {
	// An extension property and a relation on the entity never reach the decoded model.
	raw := `{"ok":true,"entity":{"identifier":"example","blueprint":"_ai_skill","team":[],"relations":{"owner":"x"},"properties":{"name":"example","description":"d","x_custom":"keep","metadata":{"a":1},"files":[{"path":"a.md","content":"c"}],"expose_through_port_ai":false}}}`
	e, err := decodeAISkill([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if e.Properties.Name != "example" || len(e.Properties.Files) != 1 || e.Properties.ExposeThroughPortAI == nil || *e.Properties.ExposeThroughPortAI {
		t.Errorf("decoded entity = %+v", e)
	}
	if string(e.Properties.Metadata) != `{"a":1}` {
		t.Errorf("metadata = %s", e.Properties.Metadata)
	}
	if _, err := decodeAISkill([]byte(`{"ok":true}`)); err == nil {
		t.Error("a response without an entity must not decode")
	}
}
