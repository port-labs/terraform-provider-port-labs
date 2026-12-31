// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// workflowTestServer answers the token route and delegates every other request to handler.
func workflowTestServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, call int)) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/access_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "accessToken": "tok", "expiresIn": 3600})
			return
		}
		handler(w, r, int(calls.Add(1)))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "id", "secret", ""), &calls
}

func workflowEnvelope(w http.ResponseWriter, identifier string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true,"workflow":{"identifier":"` + identifier + `","workflowVersionIdentifier":"wfv_aaaaaaaaaaaaaaaa","nodes":[{"identifier":"n","config":{"type":"KAFKA","timeoutMinutes":120}}],"connections":[]}}`))
}

func TestWorkflowClient_decodesEnvelopeWithNumbers(t *testing.T) {
	c, _ := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { workflowEnvelope(w, "wf-1") })
	wf, err := c.CreateWorkflow(context.Background(), map[string]any{"identifier": "wf-1"})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}
	if wf.Identifier != "wf-1" || wf.WorkflowVersionIdentifier == nil || *wf.WorkflowVersionIdentifier != "wfv_aaaaaaaaaaaaaaaa" {
		t.Fatalf("unexpected workflow %+v", wf)
	}
	cfg, _ := wf.Nodes[0]["config"].(map[string]any)
	if _, ok := cfg["timeoutMinutes"].(json.Number); !ok {
		t.Fatalf("numbers must decode as json.Number, got %T", cfg["timeoutMinutes"])
	}
}

func TestWorkflowClient_errorMapping(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr func(error) bool
		wantMsg []string
	}{
		{"404 is ErrNotFound", http.StatusNotFound, `{"ok":false}`, func(e error) bool { return errors.Is(e, ErrNotFound) }, nil},
		{"409 wraps ErrConflict", http.StatusConflict, `{"ok":false,"error":"conflict","message":"already there"}`,
			func(e error) bool { return errors.Is(e, ErrConflict) }, []string{"already there", "trace-1"}},
		{"412 carries Port's message and trace id", http.StatusPreconditionFailed, `{"ok":false,"error":"precondition_failed","message":"workflow changed"}`,
			func(e error) bool {
				var we *WorkflowError
				return errors.As(e, &we) && we.Status == http.StatusPreconditionFailed
			}, []string{"412", "workflow changed", "trace_id=trace-1"}},
		{"422 carries the message", http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"nodes/3 is invalid"}`,
			func(e error) bool {
				var we *WorkflowError
				return errors.As(e, &we) && we.Code == "invalid_request"
			}, []string{"nodes/3 is invalid", "trace-1"}},
		{"403", http.StatusForbidden, `{"ok":false,"message":"missing permission"}`,
			func(e error) bool {
				var we *WorkflowError
				return errors.As(e, &we) && we.Status == http.StatusForbidden
			}, []string{"missing permission"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("X-Trace-Id", "trace-1")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := c.UpdateWorkflow(context.Background(), "wf-1", map[string]any{"identifier": "wf-1"})
			if err == nil || !tc.wantErr(err) {
				t.Fatalf("unexpected error %v", err)
			}
			for _, want := range tc.wantMsg {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err.Error(), want)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("a %d answer must not be retried, got %d calls", tc.status, calls.Load())
			}
		})
	}
}

func TestWorkflowClient_deleteNotFoundIsSuccess(t *testing.T) {
	c, _ := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(http.StatusNotFound) })
	if err := c.DeleteWorkflow(context.Background(), "gone"); err != nil {
		t.Fatalf("DeleteWorkflow on 404: %v", err)
	}
}

// Port answers 400 "Body cannot be empty when content-type is set to 'application/json'" to a bodyless request that
// sets Content-Type, so only requests with a body may carry it.
func TestWorkflowClient_contentTypeOnlyWithBody(t *testing.T) {
	type seen struct{ method, contentType string }
	var got []seen
	c, _ := workflowTestServer(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		got = append(got, seen{r.Method, r.Header.Get("Content-Type")})
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		workflowEnvelope(w, "wf-1")
	})
	ctx := context.Background()
	if _, err := c.CreateWorkflow(ctx, map[string]any{"identifier": "wf-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetWorkflow(ctx, "wf-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateWorkflow(ctx, "wf-1", map[string]any{"identifier": "wf-1"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteWorkflow(ctx, "wf-1"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		http.MethodPost: "application/json", http.MethodPut: "application/json",
		http.MethodGet: "", http.MethodDelete: "",
	}
	if len(got) != 4 {
		t.Fatalf("got %d requests, want 4: %+v", len(got), got)
	}
	for _, s := range got {
		if s.contentType != want[s.method] {
			t.Errorf("%s Content-Type = %q, want %q", s.method, s.contentType, want[s.method])
		}
	}
}

func TestWorkflowClient_pathEscapesIdentifier(t *testing.T) {
	var got string
	c, _ := workflowTestServer(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		got = r.URL.EscapedPath()
		workflowEnvelope(w, "a:b")
	})
	if _, err := c.GetWorkflow(context.Background(), "a/b c"); err != nil {
		t.Fatal(err)
	}
	if got != "/v1/workflows/a%2Fb%20c" {
		t.Fatalf("path = %q", got)
	}
}

func TestWorkflowClient_retry429AllMethods(t *testing.T) {
	old := workflowBackoffBase
	workflowBackoffBase = time.Millisecond
	t.Cleanup(func() { workflowBackoffBase = old })

	calls := map[string]func(*Client) error{
		http.MethodPost: func(c *Client) error {
			_, err := c.CreateWorkflow(context.Background(), map[string]any{"identifier": "wf-1"})
			return err
		},
		http.MethodGet: func(c *Client) error { _, err := c.GetWorkflow(context.Background(), "wf-1"); return err },
		http.MethodPut: func(c *Client) error {
			_, err := c.UpdateWorkflow(context.Background(), "wf-1", map[string]any{"identifier": "wf-1"})
			return err
		},
		http.MethodDelete: func(c *Client) error { return c.DeleteWorkflow(context.Background(), "wf-1") },
		"LIST":            func(c *Client) error { _, err := c.ListWorkflows(context.Background()); return err },
	}
	headers := map[string]string{"with Retry-After": "0", "without headers": ""}
	for name, call := range calls {
		for hname, retryAfter := range headers {
			t.Run(name+" "+hname, func(t *testing.T) {
				c, count := workflowTestServer(t, func(w http.ResponseWriter, r *http.Request, n int) {
					if n == 1 {
						if retryAfter != "" {
							w.Header().Set("Retry-After", retryAfter)
						}
						w.WriteHeader(http.StatusTooManyRequests)
						_, _ = w.Write([]byte(`{"ok":false,"message":"slow down"}`))
						return
					}
					switch {
					case r.Method == http.MethodDelete:
						_, _ = w.Write([]byte(`{"ok":true}`))
					case name == "LIST":
						_, _ = w.Write([]byte(`{"ok":true,"workflows":[{"identifier":"wf-1"}]}`))
					default:
						workflowEnvelope(w, "wf-1")
					}
				})
				if err := call(c); err != nil {
					t.Fatalf("expected success after one retry: %v", err)
				}
				if count.Load() != 2 {
					t.Fatalf("expected 2 requests, got %d", count.Load())
				}
			})
		}
	}
}

func TestWorkflowClient_retryBounds(t *testing.T) {
	old := workflowBackoffBase
	workflowBackoffBase = time.Millisecond
	t.Cleanup(func() { workflowBackoffBase = old })

	t.Run("429 forever stops at the attempt limit", func(t *testing.T) {
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := c.GetWorkflow(context.Background(), "wf-1")
		var we *WorkflowError
		if !errors.As(err, &we) || we.Status != http.StatusTooManyRequests {
			t.Fatalf("expected a 429 WorkflowError, got %v", err)
		}
		if count.Load() != workflowMaxAttempts {
			t.Fatalf("expected %d attempts, got %d", workflowMaxAttempts, count.Load())
		}
	})
	t.Run("GET and DELETE retry a 500", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, n int) {
				if n == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if method == http.MethodDelete {
					_, _ = w.Write([]byte(`{"ok":true}`))
					return
				}
				workflowEnvelope(w, "wf-1")
			})
			var err error
			if method == http.MethodGet {
				_, err = c.GetWorkflow(context.Background(), "wf-1")
			} else {
				err = c.DeleteWorkflow(context.Background(), "wf-1")
			}
			if err != nil || count.Load() != 2 {
				t.Fatalf("%s: err=%v calls=%d", method, err, count.Load())
			}
		}
	})
	t.Run("POST and PUT send a 500 once", func(t *testing.T) {
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"ok":false,"message":"boom"}`))
		})
		if _, err := c.CreateWorkflow(context.Background(), map[string]any{"identifier": "wf-1"}); err == nil {
			t.Fatal("expected an error")
		}
		if _, err := c.UpdateWorkflow(context.Background(), "wf-1", map[string]any{"identifier": "wf-1"}); err == nil {
			t.Fatal("expected an error")
		}
		if count.Load() != 2 {
			t.Fatalf("POST and PUT must each be sent once, got %d requests", count.Load())
		}
	})
	t.Run("a cancelled context stops the retries", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
			cancel()
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := c.GetWorkflow(ctx, "wf-1")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if count.Load() != 1 {
			t.Fatalf("expected one request, got %d", count.Load())
		}
	})
}

func TestWorkflowClient_refreshesTokenOnceOn401(t *testing.T) {
	var tokens, workflowCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/access_token" {
			tokens.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "accessToken": "tok", "expiresIn": 3600})
			return
		}
		if workflowCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		workflowEnvelope(w, "wf-1")
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "id", "secret", "")
	if _, err := c.GetWorkflow(context.Background(), "wf-1"); err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}
	if tokens.Load() != 2 || workflowCalls.Load() != 2 {
		t.Fatalf("expected one refresh and one replay: tokens=%d calls=%d", tokens.Load(), workflowCalls.Load())
	}
}

func TestWorkflowClient_listReturnsSummaries(t *testing.T) {
	c, count := workflowTestServer(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		if r.URL.RawQuery != "" {
			t.Errorf("the list request must send no query parameters, got %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"ok":true,"workflows":[{"identifier":"a","title":"Alpha"},{"identifier":"b"}]}`))
	})
	got, err := c.ListWorkflows(context.Background())
	if err != nil || len(got) != 2 || got[0].Title == nil || *got[0].Title != "Alpha" || count.Load() != 1 {
		t.Fatalf("ListWorkflows = %+v, %v (calls %d)", got, err, count.Load())
	}
}

func TestWorkflowClient_retryDelayHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "2")
	if d := workflowRetryDelay(h, 1); d != 2*time.Second {
		t.Fatalf("Retry-After seconds: %v", d)
	}
	h = http.Header{}
	h.Set("X-Ratelimit-Reset", "3")
	if d := workflowRetryDelay(h, 1); d != 3*time.Second {
		t.Fatalf("x-ratelimit-reset: %v", d)
	}
	h = http.Header{}
	h.Set("Retry-After", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
	if d := workflowRetryDelay(h, 1); d != workflowMaxDelay {
		t.Fatalf("a far HTTP date is capped, got %v", d)
	}
	if d := workflowRetryDelay(http.Header{}, 3); d < 4*workflowBackoffBase || d > 6*workflowBackoffBase {
		t.Fatalf("exponential backoff for attempt 3: %v", d)
	}
}

func workflowFastConsistency(t *testing.T, timeout time.Duration) {
	t.Helper()
	oldTimeout, oldPoll := WorkflowConsistencyTimeout, WorkflowConsistencyPoll
	WorkflowConsistencyTimeout, WorkflowConsistencyPoll = timeout, time.Millisecond
	t.Cleanup(func() { WorkflowConsistencyTimeout, WorkflowConsistencyPoll = oldTimeout, oldPoll })
}

// F-smoke-basic: a 404 right after the POST is retried until the workflow is readable.
func TestWorkflowClient_waitReadable(t *testing.T) {
	workflowFastConsistency(t, 5*time.Second)
	c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, n int) {
		if n <= 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		workflowEnvelope(w, "wf-1")
	})
	wf, err := c.WaitWorkflowReadable(context.Background(), "wf-1")
	if err != nil || wf == nil || wf.Identifier != "wf-1" {
		t.Fatalf("WaitWorkflowReadable: %v %v", wf, err)
	}
	if count.Load() != 3 {
		t.Fatalf("requests = %d, want 3", count.Load())
	}
}

func TestWorkflowClient_waitReadableBounds(t *testing.T) {
	t.Run("404 forever ends as not found at the timeout", func(t *testing.T) {
		workflowFastConsistency(t, 30*time.Millisecond)
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(http.StatusNotFound) })
		if _, err := c.WaitWorkflowReadable(context.Background(), "wf-1"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		if count.Load() < 2 {
			t.Fatalf("expected the read to be repeated, got %d requests", count.Load())
		}
	})
	t.Run("another error is returned at once", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(http.StatusForbidden) })
		var we *WorkflowError
		if _, err := c.WaitWorkflowReadable(context.Background(), "wf-1"); !errors.As(err, &we) || we.Status != http.StatusForbidden {
			t.Fatalf("expected a 403 WorkflowError, got %v", err)
		}
		if count.Load() != 1 {
			t.Fatalf("requests = %d, want 1", count.Load())
		}
	})
	t.Run("a cancelled context stops the wait", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		c, _ := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
			cancel()
			w.WriteHeader(http.StatusNotFound)
		})
		if _, err := c.WaitWorkflowReadable(ctx, "wf-1"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("expected a context error, got %v", err)
		}
	})
}

func TestWorkflowClient_waitGone(t *testing.T) {
	t.Run("stale reads, then not found", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, n int) {
			if n <= 2 {
				workflowEnvelope(w, "wf-1")
				return
			}
			w.WriteHeader(http.StatusNotFound)
		})
		if err := c.WaitWorkflowGone(context.Background(), "wf-1"); err != nil {
			t.Fatalf("WaitWorkflowGone: %v", err)
		}
		if count.Load() != 3 {
			t.Fatalf("requests = %d, want 3", count.Load())
		}
	})
	t.Run("still readable at the timeout is an error", func(t *testing.T) {
		workflowFastConsistency(t, 30*time.Millisecond)
		c, _ := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { workflowEnvelope(w, "wf-1") })
		if err := c.WaitWorkflowGone(context.Background(), "wf-1"); err == nil || !strings.Contains(err.Error(), "still readable") {
			t.Fatalf("expected a still-readable error, got %v", err)
		}
	})
	t.Run("another error is returned", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		c, _ := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(http.StatusForbidden) })
		var we *WorkflowError
		if err := c.WaitWorkflowGone(context.Background(), "wf-1"); !errors.As(err, &we) || we.Status != http.StatusForbidden {
			t.Fatalf("expected a 403 WorkflowError, got %v", err)
		}
	})
}

func TestWorkflowClient_waitVersion(t *testing.T) {
	versioned := func(w http.ResponseWriter, version string) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "workflow": map[string]any{"identifier": "wf-1", "workflowVersionIdentifier": version}})
	}
	t.Run("old versions and not found are lag", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, n int) {
			switch n {
			case 1:
				w.WriteHeader(http.StatusNotFound)
			case 2:
				versioned(w, "v1")
			default:
				versioned(w, "v2")
			}
		})
		wf, err := c.WaitWorkflowVersion(context.Background(), "wf-1", "v2")
		if err != nil || wf == nil || *wf.WorkflowVersionIdentifier != "v2" || count.Load() != 3 {
			t.Fatalf("WaitWorkflowVersion: %v %v after %d requests", wf, err, count.Load())
		}
	})
	t.Run("a version that never shows is an error naming both versions", func(t *testing.T) {
		workflowFastConsistency(t, 30*time.Millisecond)
		c, _ := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { versioned(w, "v1") })
		wf, err := c.WaitWorkflowVersion(context.Background(), "wf-1", "v2")
		if err == nil || wf != nil || !strings.Contains(err.Error(), "v1") || !strings.Contains(err.Error(), "v2") {
			t.Fatalf("expected an error naming v1 and v2, got %v %v", wf, err)
		}
	})
	t.Run("another error is returned at once", func(t *testing.T) {
		workflowFastConsistency(t, 5*time.Second)
		c, count := workflowTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(http.StatusForbidden) })
		var we *WorkflowError
		if _, err := c.WaitWorkflowVersion(context.Background(), "wf-1", "v2"); !errors.As(err, &we) || count.Load() != 1 {
			t.Fatalf("expected one 403, got %v after %d requests", err, count.Load())
		}
	})
}
