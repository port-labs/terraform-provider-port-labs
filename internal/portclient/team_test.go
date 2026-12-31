// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type teamRecordedRequest struct {
	Method     string
	Path       string
	RequestURI string
	RawQuery   string
	Body       string
}

// teamTestServer answers every request through handler and records it. The auth route is answered by the client's
// static token, so it is never called.
func teamTestServer(t *testing.T, handler func(n int, r *http.Request, w http.ResponseWriter)) (*Client, func() []teamRecordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var recorded []teamRecordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		recorded = append(recorded, teamRecordedRequest{r.Method, r.URL.Path, r.RequestURI, r.URL.RawQuery, string(body)})
		n := len(recorded)
		mu.Unlock()
		handler(n, r, w)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "id", "secret", "static-token"), func() []teamRecordedRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]teamRecordedRequest(nil), recorded...)
	}
}

func teamWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func teamOKBody(name string) map[string]any {
	return map[string]any{"ok": true, "team": map[string]any{"name": name, "users": []any{}}}
}

func teamShrinkBackoff(t *testing.T) {
	t.Helper()
	oldBase, oldMax := teamRetryBase, teamRetryMax
	teamRetryBase, teamRetryMax = time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { teamRetryBase, teamRetryMax = oldBase, oldMax })
}

func TestTeamClient_Retry429(t *testing.T) {
	teamShrinkBackoff(t)
	ctx := context.Background()

	t.Run("get with Retry-After zero", func(t *testing.T) {
		c, reqs := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				teamWriteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "rate_limited"})
				return
			}
			teamWriteJSON(w, http.StatusOK, teamOKBody("a team"))
		})
		team, err := c.GetTeam(ctx, "a team")
		if err != nil || team.Name != "a team" {
			t.Fatalf("GetTeam = %+v, %v", team, err)
		}
		if got := len(reqs()); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
	})

	t.Run("429 without a rate header", func(t *testing.T) {
		c, reqs := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
			if n == 1 {
				teamWriteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "rate_limited"})
				return
			}
			teamWriteJSON(w, http.StatusOK, teamOKBody("a team"))
		})
		if _, err := c.GetTeam(ctx, "a team"); err != nil {
			t.Fatalf("GetTeam: %v", err)
		}
		if got := len(reqs()); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
	})

	t.Run("429 with x-ratelimit-reset", func(t *testing.T) {
		c, reqs := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
			if n == 1 {
				w.Header().Set("X-Ratelimit-Reset", "0")
				teamWriteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "rate_limited"})
				return
			}
			teamWriteJSON(w, http.StatusOK, teamOKBody("a team"))
		})
		if _, err := c.GetTeam(ctx, "a team"); err != nil {
			t.Fatalf("GetTeam: %v", err)
		}
		if got := len(reqs()); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
	})

	t.Run("post 429 then 200 sends exactly two posts", func(t *testing.T) {
		c, reqs := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				teamWriteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "rate_limited"})
				return
			}
			teamWriteJSON(w, http.StatusOK, teamOKBody("new-team"))
		})
		if _, err := c.CreateTeam(ctx, map[string]any{"name": "new-team"}); err != nil {
			t.Fatalf("CreateTeam: %v", err)
		}
		got := reqs()
		if len(got) != 2 || got[0].Method != http.MethodPost || got[1].Method != http.MethodPost {
			t.Fatalf("requests = %+v, want two POSTs", got)
		}
		if got[0].Body != got[1].Body || got[1].Body == "" {
			t.Fatalf("the retried POST must carry the same body, got %q then %q", got[0].Body, got[1].Body)
		}
	})

	t.Run("429 forever stops after the bound", func(t *testing.T) {
		c, reqs := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
			w.Header().Set("Retry-After", "0")
			teamWriteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "rate_limited", "message": "slow down"})
		})
		_, err := c.GetTeam(ctx, "a team")
		var apiErr *TeamAPIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
			t.Fatalf("err = %v, want a 429 TeamAPIError", err)
		}
		if got := len(reqs()); got != teamMaxAttempts {
			t.Fatalf("requests = %d, want %d", got, teamMaxAttempts)
		}
	})

	t.Run("cancelled context returns promptly", func(t *testing.T) {
		oldBase, oldMax := teamRetryBase, teamRetryMax
		teamRetryBase, teamRetryMax = time.Hour, time.Hour
		t.Cleanup(func() { teamRetryBase, teamRetryMax = oldBase, oldMax })
		c, _ := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
			teamWriteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "rate_limited"})
		})
		cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		started := time.Now()
		_, err := c.GetTeam(cctx, "a team")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context deadline exceeded", err)
		}
		if time.Since(started) > 5*time.Second {
			t.Fatalf("took %v", time.Since(started))
		}
	})
}

func TestTeamRetryDelay(t *testing.T) {
	oldBase, oldMax := teamRetryBase, teamRetryMax
	teamRetryBase, teamRetryMax = 100*time.Millisecond, 10*time.Second
	t.Cleanup(func() { teamRetryBase, teamRetryMax = oldBase, oldMax })

	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	if d := teamRetryDelay(h("Retry-After", "3"), 0); d != 3*time.Second {
		t.Errorf("Retry-After 3 = %v", d)
	}
	if d := teamRetryDelay(h("Retry-After", "3600"), 0); d != 10*time.Second {
		t.Errorf("Retry-After is capped, got %v", d)
	}
	if d := teamRetryDelay(h("X-Ratelimit-Reset", "2"), 0); d != 2*time.Second {
		t.Errorf("x-ratelimit-reset 2 = %v", d)
	}
	if d := teamRetryDelay(h("Retry-After", "1", "X-Ratelimit-Reset", "9"), 0); d != time.Second {
		t.Errorf("Retry-After wins over x-ratelimit-reset, got %v", d)
	}
	date := time.Now().Add(4 * time.Second).UTC().Format(http.TimeFormat)
	if d := teamRetryDelay(h("Retry-After", date), 0); d < 2*time.Second || d > 5*time.Second {
		t.Errorf("Retry-After HTTP date = %v", d)
	}
	for attempt := 0; attempt < 3; attempt++ {
		d := teamRetryDelay(h(), attempt)
		lo := teamRetryBase << attempt
		if d < lo || d > lo+teamRetryBase {
			t.Errorf("backoff attempt %d = %v, want within [%v, %v]", attempt, d, lo, lo+teamRetryBase)
		}
	}
}

func TestTeamClient_RequestShape(t *testing.T) {
	ctx := context.Background()
	c, reqs := teamTestServer(t, func(n int, r *http.Request, w http.ResponseWriter) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/teams":
			teamWriteJSON(w, http.StatusOK, map[string]any{"ok": true, "teams": []any{map[string]any{"name": "a"}}})
		case r.Method == http.MethodDelete:
			teamWriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			teamWriteJSON(w, http.StatusOK, teamOKBody("x"))
		}
	})

	for _, name := range []string{"team:x", "two words"} {
		if _, err := c.GetTeam(ctx, name); err != nil {
			t.Fatalf("GetTeam(%q): %v", name, err)
		}
		if _, err := c.PatchTeam(ctx, name, map[string]any{"description": "d"}); err != nil {
			t.Fatalf("PatchTeam(%q): %v", name, err)
		}
		if err := c.DeleteTeam(ctx, name); err != nil {
			t.Fatalf("DeleteTeam(%q): %v", name, err)
		}
	}
	if _, err := c.CreateTeam(ctx, map[string]any{"name": "n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListTeams(ctx); err != nil {
		t.Fatal(err)
	}

	got := reqs()
	if len(got) != 8 {
		t.Fatalf("requests = %d, want 8: %+v", len(got), got)
	}
	const wantGetQuery = "fields=name&fields=description&fields=provider&fields=createdAt&fields=updatedAt&fields=users.email"
	const wantListQuery = "fields=name&fields=description&fields=provider&fields=createdAt&fields=updatedAt"
	for _, r := range got {
		if r.Method == http.MethodPut {
			t.Errorf("a PUT was sent: %+v", r)
		}
		if len(r.Path) < len("/v1/teams") || r.Path[:len("/v1/teams")] != "/v1/teams" {
			t.Errorf("path outside /v1/teams: %s", r.Path)
		}
		if r.Method == http.MethodDelete && r.RawQuery != "" {
			t.Errorf("DELETE carries a query string: %s", r.RequestURI)
		}
	}
	checks := []struct {
		i      int
		method string
		uri    string
	}{
		{0, http.MethodGet, "/v1/teams/team:x?" + wantGetQuery},
		{1, http.MethodPatch, "/v1/teams/team:x"},
		{2, http.MethodDelete, "/v1/teams/team:x"},
		{3, http.MethodGet, "/v1/teams/two%20words?" + wantGetQuery},
		{4, http.MethodPatch, "/v1/teams/two%20words"},
		{5, http.MethodDelete, "/v1/teams/two%20words"},
		{6, http.MethodPost, "/v1/teams"},
		{7, http.MethodGet, "/v1/teams?" + wantListQuery},
	}
	for _, c := range checks {
		if got[c.i].Method != c.method || got[c.i].RequestURI != c.uri {
			t.Errorf("request %d = %s %s, want %s %s", c.i, got[c.i].Method, got[c.i].RequestURI, c.method, c.uri)
		}
	}
	if got[0].Path != "/v1/teams/team:x" || got[3].Path != "/v1/teams/two words" {
		t.Errorf("decoded paths = %q, %q", got[0].Path, got[3].Path)
	}
}

func TestTeamClient_Errors(t *testing.T) {
	teamShrinkBackoff(t)
	ctx := context.Background()

	respond := func(status int, header map[string]string) func(int, *http.Request, http.ResponseWriter) {
		return func(n int, r *http.Request, w http.ResponseWriter) {
			for k, v := range header {
				w.Header().Set(k, v)
			}
			teamWriteJSON(w, status, map[string]any{"ok": false, "error": "boom", "message": "Port says no"})
		}
	}

	c, _ := teamTestServer(t, respond(http.StatusNotFound, nil))
	if _, err := c.GetTeam(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v is not ErrNotFound", err)
	}
	if err := c.DeleteTeam(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete 404: %v is not ErrNotFound", err)
	}

	c, _ = teamTestServer(t, respond(http.StatusConflict, nil))
	if _, err := c.CreateTeam(ctx, map[string]any{"name": "x"}); !errors.Is(err, ErrConflict) {
		t.Errorf("409: %v is not ErrConflict", err)
	}

	c, _ = teamTestServer(t, respond(http.StatusUnprocessableEntity, map[string]string{"X-Trace-Id": "trace-42"}))
	_, err := c.PatchTeam(ctx, "x", map[string]any{"users": []string{"nobody@example.com"}})
	var apiErr *TeamAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("422: %v is not a TeamAPIError", err)
	}
	if apiErr.Status != 422 || apiErr.Message != "Port says no" || apiErr.TraceID != "trace-42" {
		t.Errorf("422 error = %+v", apiErr)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		t.Errorf("422 must not match ErrNotFound or ErrConflict")
	}

	c, reqs := teamTestServer(t, respond(http.StatusInternalServerError, nil))
	if _, err := c.CreateTeam(ctx, map[string]any{"name": "x"}); err == nil {
		t.Fatal("POST 500 returned no error")
	}
	if got := reqs(); len(got) != 1 {
		t.Errorf("a POST answered with 500 was sent %d times, want exactly 1", len(got))
	}
}

func TestTeamUsersDecoding(t *testing.T) {
	cases := []struct {
		name string
		json string
		want []string
	}{
		{"objects", `{"name":"t","users":[{"email":"a@x"},{"email":"b@x","status":"Active"}]}`, []string{"a@x", "b@x"}},
		{"strings", `{"name":"t","users":["a@x"]}`, []string{"a@x"}},
		{"empty", `{"name":"t","users":[]}`, []string{}},
		{"null", `{"name":"t","users":null}`, nil},
		{"absent", `{"name":"t"}`, nil},
		{"no email", `{"name":"t","users":[{"firstName":"n"}]}`, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var team Team
			if err := json.Unmarshal([]byte(tc.json), &team); err != nil {
				t.Fatal(err)
			}
			if len(team.Users) != len(tc.want) {
				t.Fatalf("users = %v, want %v", team.Users, tc.want)
			}
			for i := range tc.want {
				if team.Users[i] != tc.want[i] {
					t.Fatalf("users = %v, want %v", team.Users, tc.want)
				}
			}
		})
	}
}

func TestTeamDecodeScalars(t *testing.T) {
	var team Team
	raw := `{"name":"t","description":null,"provider":"azure","createdAt":"2026-01-02T03:04:05.000Z"}`
	if err := json.Unmarshal([]byte(raw), &team); err != nil {
		t.Fatal(err)
	}
	if team.Description != "" || team.Provider != "azure" || team.CreatedAt != "2026-01-02T03:04:05.000Z" || team.UpdatedAt != "" {
		t.Fatalf("team = %+v", team)
	}
}
