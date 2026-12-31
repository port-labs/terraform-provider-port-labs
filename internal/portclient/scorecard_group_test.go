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

// These tests replace package-level timing hooks, so none of them runs in parallel.

type scorecardGroupTestRequest struct {
	Method   string
	Path     string
	RawPath  string
	RawQuery string
	Body     string
}

type scorecardGroupTestServer struct {
	mu       sync.Mutex
	requests []scorecardGroupTestRequest
	respond  func(n int, r *http.Request, body string) (status int, header map[string]string, payload string)
	srv      *httptest.Server
}

func newScorecardGroupTestServer(t *testing.T, respond func(n int, r *http.Request, body string) (int, map[string]string, string)) *scorecardGroupTestServer {
	t.Helper()
	s := &scorecardGroupTestServer{respond: respond}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, scorecardGroupTestRequest{
			Method: r.Method, Path: r.URL.Path, RawPath: r.URL.EscapedPath(), RawQuery: r.URL.RawQuery, Body: string(raw),
		})
		n := len(s.requests)
		s.mu.Unlock()
		status, header, payload := s.respond(n, r, string(raw))
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *scorecardGroupTestServer) client() *Client {
	return NewClient(s.srv.URL, "", "", "static-token")
}

func (s *scorecardGroupTestServer) all() []scorecardGroupTestRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]scorecardGroupTestRequest(nil), s.requests...)
}

// scorecardGroupRecordSleeps replaces the sleeper and restores it after the test.
func scorecardGroupRecordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	var slept []time.Duration
	prevSleep, prevDelay := scorecardGroupSleep, scorecardGroupBaseDelay
	scorecardGroupSleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		return ctx.Err()
	}
	scorecardGroupBaseDelay = time.Second
	t.Cleanup(func() { scorecardGroupSleep, scorecardGroupBaseDelay = prevSleep, prevDelay })
	return &slept
}

const scorecardGroupTestOKBody = `{"ok":true,"scorecardGroup":{"identifier":"g","title":"G"}}`

func TestScorecardGroupClient_WriteBodies(t *testing.T) {
	cases := []struct {
		name   string
		call   func(c *Client, body any) error
		method string
		path   string
		body   string
	}{
		{
			name: "shared create",
			call: func(c *Client, body any) error {
				_, err := c.CreateScorecardGroup(context.Background(), body)
				return err
			},
			method: http.MethodPost,
			path:   "/v1/scorecard-groups",
			body:   `{"identifier":"g","title":"G","blueprints":["a","b"],"rules":[{"identifier":"r","title":"R","level":"Basic","query":{"combinator":"and","conditions":[{"property":"x","operator":"=","value":1},null]}}],"filters":{"a":{"combinator":"or","conditions":[{"property":"p","operator":"isEmpty"}]}},"groupProperties":{}}`,
		},
		{
			name: "per blueprint create",
			call: func(c *Client, body any) error {
				_, err := c.CreateScorecardGroup(context.Background(), body)
				return err
			},
			method: http.MethodPost,
			path:   "/v1/scorecard-groups",
			body:   `{"identifier":"g","title":"G","scorecards":{"a":{"filter":{"combinator":"and","conditions":[]},"rules":[]}}}`,
		},
		{
			name: "update",
			call: func(c *Client, body any) error {
				_, err := c.PutScorecardGroup(context.Background(), "g", body)
				return err
			},
			method: http.MethodPut,
			path:   "/v1/scorecard-groups/g",
			body:   `{"identifier":"g","title":"G2","blueprints":["a"],"rules":[]}`,
		},
		{
			name: "from scorecard",
			call: func(c *Client, body any) error {
				_, err := c.CreateScorecardGroupFromScorecard(context.Background(), "s", body)
				return err
			},
			method: http.MethodPost,
			path:   "/v1/scorecard-groups/from-scorecard/s",
			body:   `{"identifier":"g","title":"G","blueprints":["a"],"rules":[]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
				return 200, nil, scorecardGroupTestOKBody
			})
			// The body is a map decoded from the exact JSON so raw conditions (1, null) survive encoding.
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
				t.Fatal(err)
			}
			if err := tc.call(srv.client(), body); err != nil {
				t.Fatal(err)
			}
			reqs := srv.all()
			if len(reqs) != 1 {
				t.Fatalf("got %d requests, want 1", len(reqs))
			}
			if reqs[0].Method != tc.method || reqs[0].Path != tc.path || reqs[0].RawQuery != "" {
				t.Errorf("got %s %s?%s, want %s %s", reqs[0].Method, reqs[0].Path, reqs[0].RawQuery, tc.method, tc.path)
			}
			var got, want map[string]any
			if err := json.Unmarshal([]byte(reqs[0].Body), &got); err != nil {
				t.Fatalf("request body is not JSON: %v", err)
			}
			_ = json.Unmarshal([]byte(tc.body), &want)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("body\n got:  %s\n want: %s", gotJSON, wantJSON)
			}
		})
	}

	t.Run("typed group keeps raw values and omits null fields", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 200, nil, scorecardGroupTestOKBody
		})
		body := ScorecardGroup{
			Identifier:      "g",
			Title:           "G",
			Blueprints:      []string{"a", "b"},
			GroupProperties: map[string]json.RawMessage{},
			Rules: []ScorecardGroupRule{{
				Identifier: "r", Title: "R", Level: "Basic",
				Query: ScorecardGroupQuery{Combinator: "and", Conditions: []json.RawMessage{json.RawMessage(`1`), json.RawMessage(`null`)}},
			}},
		}
		if _, err := srv.client().CreateScorecardGroup(context.Background(), body); err != nil {
			t.Fatal(err)
		}
		sent := srv.all()[0].Body
		for _, want := range []string{`"conditions":[1,null]`, `"blueprints":["a","b"]`} {
			if !strings.Contains(sent, want) {
				t.Errorf("body %s lacks %s", sent, want)
			}
		}
		for _, unwanted := range []string{"description", "scorecards", "filters", "createdAt", "levels"} {
			if strings.Contains(sent, unwanted) {
				t.Errorf("body %s must not contain %s", sent, unwanted)
			}
		}
	})
}

func TestScorecardGroupClient_PathEscaping(t *testing.T) {
	srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
		return 200, nil, scorecardGroupTestOKBody
	})
	c := srv.client()
	ctx := context.Background()
	if _, err := c.GetScorecardGroup(ctx, "a/b:c=d"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateScorecardGroupFromScorecard(ctx, "x/y", map[string]any{"identifier": "g"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteScorecardGroup(ctx, "a/b:c=d"); err != nil {
		t.Fatal(err)
	}
	reqs := srv.all()
	want := []string{"/v1/scorecard-groups/a%2Fb:c=d", "/v1/scorecard-groups/from-scorecard/x%2Fy", "/v1/scorecard-groups/a%2Fb:c=d"}
	for i, w := range want {
		if reqs[i].RawPath != w {
			t.Errorf("request %d path %q, want %q", i, reqs[i].RawPath, w)
		}
	}
}

func TestScorecardGroupClient_Retry429(t *testing.T) {
	calls := map[string]func(c *Client) error{
		http.MethodGet: func(c *Client) error { _, err := c.GetScorecardGroup(context.Background(), "g"); return err },
		http.MethodPost: func(c *Client) error {
			_, err := c.CreateScorecardGroup(context.Background(), map[string]any{"identifier": "g"})
			return err
		},
		http.MethodPut: func(c *Client) error {
			_, err := c.PutScorecardGroup(context.Background(), "g", map[string]any{"identifier": "g"})
			return err
		},
		http.MethodDelete: func(c *Client) error { return c.DeleteScorecardGroup(context.Background(), "g") },
	}
	headers := []struct {
		name   string
		header map[string]string
		want   time.Duration
	}{
		{"Retry-After", map[string]string{"Retry-After": "1"}, time.Second},
		{"x-ratelimit-reset", map[string]string{"x-ratelimit-reset": "2"}, 2 * time.Second},
		{"no headers", nil, time.Second},
	}
	for method, call := range calls {
		for _, h := range headers {
			t.Run(method+"/"+h.name, func(t *testing.T) {
				slept := scorecardGroupRecordSleeps(t)
				srv := newScorecardGroupTestServer(t, func(n int, _ *http.Request, _ string) (int, map[string]string, string) {
					if n == 1 {
						return 429, h.header, `{"ok":false,"error":"rate_limited"}`
					}
					return 200, nil, scorecardGroupTestOKBody
				})
				if err := call(srv.client()); err != nil {
					t.Fatal(err)
				}
				reqs := srv.all()
				if len(reqs) != 2 {
					t.Fatalf("got %d requests, want 2", len(reqs))
				}
				if reqs[0].Body != reqs[1].Body {
					t.Errorf("the body changed between attempts: %q vs %q", reqs[0].Body, reqs[1].Body)
				}
				if len(*slept) != 1 || (*slept)[0] != h.want {
					t.Errorf("slept %v, want [%v]", *slept, h.want)
				}
			})
		}
	}

	t.Run("exponential backoff without headers", func(t *testing.T) {
		slept := scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(n int, _ *http.Request, _ string) (int, map[string]string, string) {
			if n <= 3 {
				return 429, nil, `{}`
			}
			return 200, nil, scorecardGroupTestOKBody
		})
		if _, err := srv.client().GetScorecardGroup(context.Background(), "g"); err != nil {
			t.Fatal(err)
		}
		want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
		if len(*slept) != len(want) {
			t.Fatalf("slept %v, want %v", *slept, want)
		}
		for i := range want {
			if (*slept)[i] != want[i] {
				t.Errorf("sleep %d = %v, want %v", i, (*slept)[i], want[i])
			}
		}
	})

	t.Run("seven 429 answers give an error after six attempts", func(t *testing.T) {
		scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 429, nil, `{"ok":false,"error":"rate_limited","message":"slow down"}`
		})
		_, err := srv.client().CreateScorecardGroup(context.Background(), map[string]any{"identifier": "g"})
		var apiErr *ScorecardGroupAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 {
			t.Fatalf("want a 429 ScorecardGroupAPIError, got %v", err)
		}
		if got := len(srv.all()); got != 6 {
			t.Errorf("got %d attempts, want 6", got)
		}
	})

	t.Run("cancelled context stops waiting", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 429, map[string]string{"Retry-After": "30"}, `{}`
		})
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		_, err := srv.client().GetScorecardGroup(ctx, "g")
		if err == nil {
			t.Fatal("want an error")
		}
		if time.Since(start) > 5*time.Second {
			t.Errorf("the wait was not interrupted: %v", time.Since(start))
		}
		if got := len(srv.all()); got != 1 {
			t.Errorf("got %d requests, want 1", got)
		}
	})
}

func TestScorecardGroupClient_Retry5xx(t *testing.T) {
	idempotent := map[string]func(c *Client) error{
		http.MethodGet: func(c *Client) error { _, err := c.GetScorecardGroup(context.Background(), "g"); return err },
		http.MethodPut: func(c *Client) error {
			_, err := c.PutScorecardGroup(context.Background(), "g", map[string]any{"identifier": "g"})
			return err
		},
		http.MethodDelete: func(c *Client) error { return c.DeleteScorecardGroup(context.Background(), "g") },
	}
	for method, call := range idempotent {
		t.Run(method+" retried after 503", func(t *testing.T) {
			scorecardGroupRecordSleeps(t)
			srv := newScorecardGroupTestServer(t, func(n int, _ *http.Request, _ string) (int, map[string]string, string) {
				if n == 1 {
					return 503, nil, `{"ok":false}`
				}
				return 200, nil, scorecardGroupTestOKBody
			})
			if err := call(srv.client()); err != nil {
				t.Fatal(err)
			}
			if got := len(srv.all()); got != 2 {
				t.Errorf("got %d requests, want 2", got)
			}
		})
		t.Run(method+" three 500 answers give an error after three attempts", func(t *testing.T) {
			scorecardGroupRecordSleeps(t)
			srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
				return 500, nil, `{"ok":false,"error":"boom"}`
			})
			err := call(srv.client())
			var apiErr *ScorecardGroupAPIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
				t.Fatalf("want a 500 ScorecardGroupAPIError, got %v", err)
			}
			if got := len(srv.all()); got != 3 {
				t.Errorf("got %d attempts, want 3", got)
			}
		})
	}

	t.Run("POST is sent exactly once after 503", func(t *testing.T) {
		scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 503, nil, `{"ok":false}`
		})
		_, err := srv.client().CreateScorecardGroup(context.Background(), map[string]any{"identifier": "g"})
		if err == nil {
			t.Fatal("want an error")
		}
		if !IsScorecardGroupAmbiguous(err) {
			t.Errorf("a 503 on POST must be ambiguous: %v", err)
		}
		if got := len(srv.all()); got != 1 {
			t.Errorf("got %d POSTs, want exactly 1", got)
		}
	})

	t.Run("POST transport error is never re-sent", func(t *testing.T) {
		scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 200, nil, scorecardGroupTestOKBody
		})
		c := srv.client()
		srv.srv.Close()
		_, err := c.CreateScorecardGroup(context.Background(), map[string]any{"identifier": "g"})
		var transportErr *ScorecardGroupTransportError
		if !errors.As(err, &transportErr) || !IsScorecardGroupAmbiguous(err) {
			t.Fatalf("want an ambiguous transport error, got %v", err)
		}
	})
}

func TestScorecardGroupClient_Errors(t *testing.T) {
	t.Run("404 is ErrNotFound", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 404, nil, `{"ok":false,"error":"not_found","message":"missing"}`
		})
		_, err := srv.client().GetScorecardGroup(context.Background(), "g")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("want ErrNotFound, got %v", err)
		}
	})

	t.Run("409 is ErrConflict", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 409, nil, `{"ok":false,"error":"already_exists","message":"exists"}`
		})
		_, err := srv.client().CreateScorecardGroup(context.Background(), map[string]any{})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("want ErrConflict, got %v", err)
		}
	})

	t.Run("403 scorecard_groups_disabled keeps every field", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 403, map[string]string{"X-Trace-Id": "t"}, `{"ok":false,"error":"scorecard_groups_disabled","message":"m"}`
		})
		err := srv.client().CheckScorecardGroupsEnabled(context.Background())
		var apiErr *ScorecardGroupAPIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("want ScorecardGroupAPIError, got %v", err)
		}
		want := ScorecardGroupAPIError{StatusCode: 403, Code: "scorecard_groups_disabled", Message: "m", DetailsPath: "", TraceID: "t"}
		if *apiErr != want {
			t.Errorf("got %+v, want %+v", *apiErr, want)
		}
	})

	t.Run("422 details.path", func(t *testing.T) {
		for name, details := range map[string]string{
			"string":   `{"path":"groupProperties.x"}`,
			"segments": `{"path":["groupProperties","x"]}`,
			"list":     `[{"path":"groupProperties.x"}]`,
		} {
			srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
				return 422, nil, `{"ok":false,"error":"invalid_request","message":"bad","details":` + details + `}`
			})
			_, err := srv.client().PutScorecardGroup(context.Background(), "g", map[string]any{})
			var apiErr *ScorecardGroupAPIError
			if !errors.As(err, &apiErr) || apiErr.DetailsPath != "groupProperties.x" {
				t.Errorf("%s: got %v", name, err)
			}
		}
	})

	t.Run("unreadable body keeps the status", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 400, nil, `<html>nope`
		})
		_, err := srv.client().GetScorecardGroup(context.Background(), "g")
		var apiErr *ScorecardGroupAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || apiErr.Code != "" || apiErr.Message != "" {
			t.Fatalf("got %+v", err)
		}
		if apiErr.Error() == "" {
			t.Error("the error text is empty")
		}
	})

	t.Run("401 with client credentials re-fetches the token once", func(t *testing.T) {
		var mu sync.Mutex
		tokens, groupCalls := 0, 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if r.URL.Path == "/v1/auth/access_token" {
				tokens++
				_, _ = io.WriteString(w, `{"ok":true,"accessToken":"tok","expiresIn":3600}`)
				return
			}
			groupCalls++
			if groupCalls == 1 {
				w.WriteHeader(401)
				_, _ = io.WriteString(w, `{"ok":false,"error":"unauthorized","message":"expired"}`)
				return
			}
			_, _ = io.WriteString(w, scorecardGroupTestOKBody)
		}))
		t.Cleanup(srv.Close)
		c := NewClient(srv.URL, "id", "secret", "")
		if _, err := c.GetScorecardGroup(context.Background(), "g"); err != nil {
			t.Fatal(err)
		}
		if tokens != 2 || groupCalls != 2 {
			t.Errorf("tokens=%d groupCalls=%d, want 2 and 2", tokens, groupCalls)
		}
	})

	t.Run("a second 401 is returned", func(t *testing.T) {
		var mu sync.Mutex
		tokens, groupCalls := 0, 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if r.URL.Path == "/v1/auth/access_token" {
				tokens++
				_, _ = io.WriteString(w, `{"ok":true,"accessToken":"tok","expiresIn":3600}`)
				return
			}
			groupCalls++
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"ok":false}`)
		}))
		t.Cleanup(srv.Close)
		c := NewClient(srv.URL, "id", "secret", "")
		_, err := c.GetScorecardGroup(context.Background(), "g")
		var apiErr *ScorecardGroupAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 401 {
			t.Fatalf("got %v", err)
		}
		if tokens != 2 || groupCalls != 2 {
			t.Errorf("tokens=%d groupCalls=%d, want 2 and 2", tokens, groupCalls)
		}
	})
}

func TestScorecardGroupClient_Decode(t *testing.T) {
	t.Run("envelope", func(t *testing.T) {
		got, err := decodeScorecardGroupBody([]byte(`{"ok":true,"scorecardGroup":{"identifier":"g","title":"G","createdAt":"2026-01-01T00:00:00Z","updatedAt":5}}`))
		if err != nil || got.Disbanded || got.Group == nil || got.Group.Identifier != "g" {
			t.Fatalf("got %+v, %v", got, err)
		}
		if got.Group.CreatedAt == nil || string(*got.Group.CreatedAt) != "2026-01-01T00:00:00Z" {
			t.Errorf("createdAt = %v", got.Group.CreatedAt)
		}
		if got.Group.UpdatedAt != nil && *got.Group.UpdatedAt != "" {
			t.Errorf("a non-string timestamp must be ignored, got %q", *got.Group.UpdatedAt)
		}
	})
	t.Run("null group is the disband signal", func(t *testing.T) {
		got, err := decodeScorecardGroupBody([]byte(`{"ok":true,"scorecardGroup":null}`))
		if err != nil || !got.Disbanded || got.Group != nil {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("bare group", func(t *testing.T) {
		got, err := decodeScorecardGroupBody([]byte(`{"identifier":"g","title":"G"}`))
		if err != nil || got.Group == nil || got.Group.Title != "G" {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	for name, raw := range map[string]string{"empty object": `{}`, "array": `[]`, "empty body": ``, "scalar": `"x"`, "null": `null`} {
		t.Run("unusable "+name, func(t *testing.T) {
			if _, err := decodeScorecardGroupBody([]byte(raw)); !errors.Is(err, ErrScorecardGroupUnusableBody) {
				t.Fatalf("want ErrScorecardGroupUnusableBody, got %v", err)
			}
		})
	}
	t.Run("through the client", func(t *testing.T) {
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 200, nil, ``
		})
		if _, err := srv.client().GetScorecardGroup(context.Background(), "g"); !errors.Is(err, ErrScorecardGroupUnusableBody) {
			t.Fatalf("want ErrScorecardGroupUnusableBody, got %v", err)
		}
	})
}

func TestScorecardGroupClient_CheckEnabledRetriesTransientListNotFound(t *testing.T) {
	entityMissing := `{"ok":false,"error":"not_found","message":"Entity with identifier \"bp_grp\" was not found"}`
	blueprintMissing := `{"ok":false,"error":"not_found","message":"Blueprint with identifier \"_scorecard_group\" was not found"}`

	t.Run("an entity 404 that clears is retried", func(t *testing.T) {
		slept := scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(n int, _ *http.Request, _ string) (int, map[string]string, string) {
			if n < 3 {
				return 404, nil, entityMissing
			}
			return 200, nil, `{"ok":true,"scorecardGroups":[]}`
		})
		if err := srv.client().CheckScorecardGroupsEnabled(context.Background()); err != nil {
			t.Fatalf("want success after the retries, got %v", err)
		}
		if n := len(srv.all()); n != 3 {
			t.Errorf("want 3 requests, got %d", n)
		}
		if len(*slept) != 2 {
			t.Errorf("want 2 waits, got %v", *slept)
		}
	})

	t.Run("a persistent entity 404 is returned after the bounded attempts", func(t *testing.T) {
		scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 404, nil, entityMissing
		})
		err := srv.client().CheckScorecardGroupsEnabled(context.Background())
		var apiErr *ScorecardGroupAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 {
			t.Fatalf("want the 404 error, got %v", err)
		}
		if n := len(srv.all()); n != scorecardGroupMaxEnablementAttempts {
			t.Errorf("want %d requests, got %d", scorecardGroupMaxEnablementAttempts, n)
		}
	})

	t.Run("a missing blueprint 404 is returned at once", func(t *testing.T) {
		slept := scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 404, nil, blueprintMissing
		})
		if err := srv.client().CheckScorecardGroupsEnabled(context.Background()); err == nil {
			t.Fatal("want an error")
		}
		if n := len(srv.all()); n != 1 || len(*slept) != 0 {
			t.Errorf("want one request and no wait, got %d requests, waits %v", n, *slept)
		}
	})

	t.Run("a 403 is returned at once", func(t *testing.T) {
		scorecardGroupRecordSleeps(t)
		srv := newScorecardGroupTestServer(t, func(int, *http.Request, string) (int, map[string]string, string) {
			return 403, nil, `{"ok":false,"error":"scorecard_groups_disabled","message":"disabled"}`
		})
		if err := srv.client().CheckScorecardGroupsEnabled(context.Background()); err == nil {
			t.Fatal("want an error")
		}
		if n := len(srv.all()); n != 1 {
			t.Errorf("want one request, got %d", n)
		}
	})
}
