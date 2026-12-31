// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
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

func init() {
	blueprintBackoffBase = time.Millisecond
}

func blueprintTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "test-token")
}

const blueprintTestBody = `{"ok":true,"blueprint":{"identifier":"svc","title":"Service","schema":{"properties":{}}}}`

func TestBlueprintClientRetries429(t *testing.T) {
	t.Parallel()
	for name, header := range map[string]string{"without headers": "", "with Retry-After": "0", "with x-ratelimit-reset": "x"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var calls int32
			c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if atomic.AddInt32(&calls, 1) <= 2 {
					switch header {
					case "0":
						w.Header().Set("Retry-After", "0")
					case "x":
						w.Header().Set("x-ratelimit-reset", "0")
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = io.WriteString(w, blueprintTestBody)
			})
			record, err := c.GetBlueprintRecord(context.Background(), "svc")
			if err != nil {
				t.Fatalf("GetBlueprintRecord: %v", err)
			}
			if record.Identifier != "svc" || atomic.LoadInt32(&calls) != 3 {
				t.Fatalf("identifier %q after %d calls, want svc after 3", record.Identifier, calls)
			}
		})
	}
}

func TestBlueprintClientRetries429OnCreate(t *testing.T) {
	t.Parallel()
	var calls int32
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, blueprintTestBody)
	})
	if _, err := c.CreateBlueprintRecord(context.Background(), map[string]any{"identifier": "svc", "title": "Service"}, BlueprintCreateOptions{}); err != nil {
		t.Fatalf("CreateBlueprintRecord: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("calls = %d, want the refused request sent again once", got)
	}
}

func TestBlueprintClientCreateIsSentOnceAfter5xx(t *testing.T) {
	t.Parallel()
	var posts, gets int32
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			atomic.AddInt32(&posts, 1)
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"ok":false,"error":"bad_gateway","message":"upstream"}`)
			return
		}
		atomic.AddInt32(&gets, 1)
		_, _ = io.WriteString(w, blueprintTestBody)
	})
	record, err := c.CreateBlueprintRecord(context.Background(), map[string]any{"identifier": "svc", "title": "Service"}, BlueprintCreateOptions{})
	if err != nil {
		t.Fatalf("CreateBlueprintRecord: %v: a blueprint that matches the request is adopted", err)
	}
	if record.Identifier != "svc" || atomic.LoadInt32(&posts) != 1 || atomic.LoadInt32(&gets) != 1 {
		t.Fatalf("posts=%d gets=%d, want one POST then one GET", posts, gets)
	}
}

func TestBlueprintClientCreateReturns5xxWhenNothingWasWritten(t *testing.T) {
	t.Parallel()
	var posts int32
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			atomic.AddInt32(&posts, 1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	_, err := c.CreateBlueprintRecord(context.Background(), map[string]any{"identifier": "svc", "title": "Service"}, BlueprintCreateOptions{})
	var apiErr *BlueprintAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("err = %v, want the original 500", err)
	}
	if atomic.LoadInt32(&posts) != 1 {
		t.Fatalf("POST sent %d times, want once", posts)
	}
}

func TestBlueprintClientRetries5xxForGetAndPatch(t *testing.T) {
	t.Parallel()
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		var calls int32
		c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if atomic.AddInt32(&calls, 1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, blueprintTestBody)
		})
		var err error
		if method == http.MethodGet {
			_, err = c.GetBlueprintRecord(context.Background(), "svc")
		} else {
			_, err = c.PatchBlueprintRecord(context.Background(), "svc", map[string]any{"title": "x"})
		}
		if err != nil || atomic.LoadInt32(&calls) != 2 {
			t.Fatalf("%s: err=%v calls=%d, want success on the second call", method, err, calls)
		}
	}
}

func TestBlueprintClientErrorKeepsTraceIDAndTypedStatus(t *testing.T) {
	t.Parallel()
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-123")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"Blueprint \"svc\" was not found"}`)
	})
	_, err := c.GetBlueprintRecord(context.Background(), "svc")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "trace_id=trace-123") || !strings.Contains(err.Error(), "was not found") {
		t.Fatalf("err = %q, want the message and the trace ID", err)
	}
}

func TestBlueprintClientConflictMatchesErrConflict(t *testing.T) {
	t.Parallel()
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"ok":false,"error":"conflict","message":"exists"}`)
	})
	_, err := c.CreateBlueprintRecord(context.Background(), map[string]any{"identifier": "svc", "title": "Service"}, BlueprintCreateOptions{})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}

func TestBlueprintClientRequestShapes(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var methods, uris []string
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		uris = append(uris, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, blueprintTestBody)
	})
	ctx := context.Background()
	catalogPage := true
	if _, err := c.CreateBlueprintRecord(ctx, map[string]any{"identifier": "team:svc/a", "title": "Service"}, BlueprintCreateOptions{CreateCatalogPage: &catalogPage}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PatchBlueprintRecord(ctx, "team:svc/a", map[string]any{"title": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteBlueprintRecord(ctx, "team:svc/a"); err != nil {
		t.Fatal(err)
	}
	wantMethods := []string{http.MethodPost, http.MethodPatch, http.MethodDelete}
	wantURIs := []string{"/v1/blueprints?create_catalog_page=true", "/v1/blueprints/team:svc%2Fa?", "/v1/blueprints/team:svc%2Fa?"}
	for i := range wantMethods {
		if methods[i] != wantMethods[i] || uris[i] != wantURIs[i] {
			t.Errorf("request %d = %s %s, want %s %s (no upsert, no delete_actions, identifier escaped)", i, methods[i], uris[i], wantMethods[i], wantURIs[i])
		}
	}
}

func TestBlueprintClientRejectsBodyWithoutBlueprint(t *testing.T) {
	t.Parallel()
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	if _, err := c.GetBlueprintRecord(context.Background(), "svc"); err == nil {
		t.Fatal("a response without a blueprint must be an error")
	}
}

func TestBlueprintClientListDecodesBlueprints(t *testing.T) {
	t.Parallel()
	c := blueprintTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"blueprints":[{"identifier":"a","title":"A"},{"identifier":"_team","title":"Team"}]}`)
	})
	records, err := c.ListBlueprintRecords(context.Background())
	if err != nil || len(records) != 2 || records[1].Identifier != "_team" {
		t.Fatalf("records = %+v, err = %v", records, err)
	}
}
