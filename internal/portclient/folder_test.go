// SPDX-License-Identifier: MPL-2.0

package portclient_test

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

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

type folderRecordedRequest struct {
	Method string
	URI    string
	Body   string
}

type folderRecorder struct {
	mu       sync.Mutex
	requests []folderRecordedRequest
}

func (r *folderRecorder) add(req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, folderRecordedRequest{Method: req.Method, URI: req.RequestURI, Body: string(body)})
}

func (r *folderRecorder) all() []folderRecordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]folderRecordedRequest(nil), r.requests...)
}

func (r *folderRecorder) count(method string) int {
	n := 0
	for _, req := range r.all() {
		if method == "" || req.Method == method {
			n++
		}
	}
	return n
}

// newFolderTestClient serves handler over a static-token client and records every request.
func newFolderTestClient(t *testing.T, handler http.HandlerFunc) (*portclient.Client, *folderRecorder) {
	t.Helper()
	rec := &folderRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "static-token"), rec
}

const (
	folderSidebarBody = `{"ok":true,"sidebar":{"identifier":"catalog","items":[
	  {"sidebarType":"page","identifier":"folder-a","title":"A page","sidebar":"catalog","parent":"other","after":"x","icon":"Apps","type":"dashboard"},
	  {"sidebarType":"folder","identifier":"folder-a","title":"Folder A","sidebar":"catalog"},
	  {"sidebarType":"folder","identifier":"folder-b","title":"Folder B","sidebar":"catalog","parent":"folder-a","after":"folder-a","icon":"Folder","_id":"1","createdAt":"2026-01-01"}
	]}}`
	folderCreatedBody = `{"ok":true,"folder":{"identifier":"folder-b","title":"Folder B","sidebar":"catalog","parent":"folder-a"}}`
)

func folderWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// folderCallAll sends one request of every method through the public client and returns the errors by method.
func folderCallAll(c *portclient.Client) map[string]error {
	ctx := context.Background()
	out := map[string]error{}
	_, out[http.MethodGet] = c.GetFolderFresh(ctx, "catalog", "folder-a")
	_, out[http.MethodPost] = c.CreateFolder(ctx, "catalog", map[string]any{"identifier": "folder-b", "title": "Folder B"})
	_, out[http.MethodPatch] = c.UpdateFolder(ctx, "catalog", "folder-b", map[string]any{"title": "New", "icon": nil})
	out[http.MethodDelete] = c.DeleteFolder(ctx, "catalog", "folder-b")
	return out
}

func folderOKBody(r *http.Request) string {
	switch r.Method {
	case http.MethodGet:
		return folderSidebarBody
	case http.MethodDelete:
		return `{"ok":true}`
	default:
		return folderCreatedBody
	}
}

// TestFolderClient_Retry429: a 429 is replayed for every method, with Retry-After, with x-ratelimit-reset and
// with neither; the wait comes from the header when there is one; the replayed body equals the first; attempts
// stop at the limit; a cancelled context stops waiting.
func TestFolderClient_Retry429(t *testing.T) {
	const base = 7 * time.Millisecond
	cases := []struct {
		name   string
		header map[string]string
		want   time.Duration
	}{
		{"retry-after", map[string]string{"Retry-After": "1"}, time.Second},
		{"ratelimit-reset", map[string]string{"X-Ratelimit-Reset": "2"}, 2 * time.Second},
		{"no-headers", nil, base},
	}
	for _, tc := range cases {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
			t.Run(tc.name+"/"+method, func(t *testing.T) {
				var waits []time.Duration
				portclient.SetFolderRetryForTest(t, base, func(_ context.Context, d time.Duration) error {
					waits = append(waits, d)
					return nil
				})
				var served atomic.Int32
				c, rec := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method == method && served.Add(1) == 1 {
						for k, v := range tc.header {
							w.Header().Set(k, v)
						}
						folderWriteJSON(w, http.StatusTooManyRequests, `{"ok":false,"error":"rate_limited","message":"slow down"}`)
						return
					}
					folderWriteJSON(w, http.StatusOK, folderOKBody(r))
				})
				if err := folderCallAll(c)[method]; err != nil {
					t.Fatalf("%s must succeed after a 429: %v", method, err)
				}
				var bodies []string
				for _, req := range rec.all() {
					if req.Method == method {
						bodies = append(bodies, req.Body)
					}
				}
				if len(bodies) != 2 || bodies[0] != bodies[1] {
					t.Fatalf("%s requests = %q, want the same body twice", method, bodies)
				}
				if len(waits) != 1 || waits[0] != tc.want {
					t.Fatalf("waits = %v, want [%v]", waits, tc.want)
				}
			})
		}
	}

	t.Run("limit", func(t *testing.T) {
		portclient.SetFolderRetryForTest(t, base, func(context.Context, time.Duration) error { return nil })
		c, rec := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, http.StatusTooManyRequests, `{"ok":false,"message":"slow down"}`)
		})
		_, err := c.CreateFolder(context.Background(), "catalog", map[string]any{"identifier": "x", "title": "X"})
		var apiErr *portclient.FolderAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("err = %v, want the 429 error", err)
		}
		if got := rec.count(http.MethodPost); got != portclient.FolderMaxRateAttemptsForTest {
			t.Fatalf("POST attempts = %d, want %d", got, portclient.FolderMaxRateAttemptsForTest)
		}
	})
}

// TestFolderClient_RetryWaitCancelled: a cancelled context ends the wait between two attempts.
func TestFolderClient_RetryWaitCancelled(t *testing.T) {
	c, rec := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		folderWriteJSON(w, http.StatusTooManyRequests, `{"ok":false,"message":"slow down"}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := c.GetFolderFresh(ctx, "catalog", "x")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the context error", err)
	}
	if time.Since(started) > 5*time.Second || rec.count("") != 1 {
		t.Fatalf("the wait did not stop with the context (took %v, %d requests)", time.Since(started), rec.count(""))
	}
}

// TestFolderClient_NoCreateReplayOn5xx: a POST is sent exactly once after a 5xx or a lost connection, and the
// error keeps the status; GET, PATCH and DELETE are replayed up to the attempt limit.
func TestFolderClient_NoCreateReplayOn5xx(t *testing.T) {
	portclient.SetFolderRetryForTest(t, time.Millisecond, func(context.Context, time.Duration) error { return nil })

	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway} {
		c, rec := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, status, `{"ok":false,"error":"boom","message":"server broke"}`)
		})
		_, err := c.CreateFolder(context.Background(), "catalog", map[string]any{"identifier": "x", "title": "X"})
		var apiErr *portclient.FolderAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != status {
			t.Fatalf("POST %d: err = %v, want the status kept", status, err)
		}
		if got := rec.count(http.MethodPost); got != 1 {
			t.Fatalf("POST after %d was sent %d times, want once", status, got)
		}
	}

	closeConn := func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}
	c, rec := newFolderTestClient(t, closeConn)
	if _, err := c.CreateFolder(context.Background(), "catalog", map[string]any{"identifier": "x", "title": "X"}); err == nil {
		t.Fatal("POST over a closed connection must fail")
	}
	if got := rec.count(http.MethodPost); got != 1 {
		t.Fatalf("POST over a closed connection was sent %d times, want once", got)
	}

	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		var served atomic.Int32
		c, rec := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == method && served.Add(1) == 1 {
				folderWriteJSON(w, http.StatusServiceUnavailable, `{"ok":false,"message":"busy"}`)
				return
			}
			folderWriteJSON(w, http.StatusOK, folderOKBody(r))
		})
		if err := folderCallAll(c)[method]; err != nil {
			t.Fatalf("%s must succeed after one 503: %v", method, err)
		}
		if got := rec.count(method); got != 2 {
			t.Fatalf("%s was sent %d times, want 2", method, got)
		}
	}

	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		c, rec := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			folderWriteJSON(w, http.StatusServiceUnavailable, `{"ok":false,"message":"busy"}`)
		})
		if err := folderCallAll(c)[method]; err == nil {
			t.Fatalf("%s must fail when Port keeps answering 503", method)
		}
		if got := rec.count(method); got != portclient.FolderMaxServerAttemptsForTest {
			t.Fatalf("%s attempts = %d, want %d", method, got, portclient.FolderMaxServerAttemptsForTest)
		}
	}
}

// TestFolderClient_Errors: typed errors, one token refresh on 401, and escaped path segments.
func TestFolderClient_Errors(t *testing.T) {
	portclient.SetFolderRetryForTest(t, time.Millisecond, func(context.Context, time.Duration) error { return nil })
	ctx := context.Background()

	c, _ := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			folderWriteJSON(w, http.StatusNotFound, `{"ok":false,"error":"not_found","message":"no such folder"}`)
		case http.MethodPost:
			folderWriteJSON(w, http.StatusConflict, `{"ok":false,"error":"conflict","message":"exists"}`)
		default:
			w.Header().Set("X-Trace-Id", "trace-42")
			folderWriteJSON(w, http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"parent is wrong"}`)
		}
	})
	if _, err := c.UpdateFolder(ctx, "catalog", "x", map[string]any{"title": "T"}); !errors.Is(err, portclient.ErrNotFound) {
		t.Errorf("404 = %v, want ErrNotFound", err)
	}
	if _, err := c.CreateFolder(ctx, "catalog", map[string]any{"identifier": "x", "title": "T"}); !errors.Is(err, portclient.ErrConflict) {
		t.Errorf("409 = %v, want ErrConflict", err)
	}
	_, err := c.GetFolderFresh(ctx, "catalog", "x")
	var apiErr *portclient.FolderAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 422 || apiErr.Message != "parent is wrong" || apiErr.TraceID != "trace-42" || apiErr.Code != "invalid_request" {
		t.Errorf("422 = %#v, want status, message, code and trace id", err)
	}
	if !strings.Contains(err.Error(), "trace-42") {
		t.Errorf("the error text must carry the trace id: %v", err)
	}

	// 401 with client credentials: one token refresh and one retry.
	var tokens, calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/access_token" {
			n := tokens.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "accessToken": "token-" + string(rune('0'+n)), "expiresIn": 3600})
			return
		}
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer token-2" {
			folderWriteJSON(w, http.StatusUnauthorized, `{"ok":false,"message":"expired"}`)
			return
		}
		folderWriteJSON(w, http.StatusOK, folderSidebarBody)
	}))
	t.Cleanup(srv.Close)
	creds := portclient.NewClient(srv.URL, "id", "secret", "")
	if _, err := creds.GetFolderFresh(ctx, "catalog", "folder-a"); err != nil {
		t.Fatalf("401 must be retried once with a new token: %v", err)
	}
	if tokens.Load() != 2 || calls.Load() != 2 {
		t.Errorf("tokens = %d, calls = %d, want 2 and 2", tokens.Load(), calls.Load())
	}

	// Path segments are escaped.
	esc, rec := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		folderWriteJSON(w, http.StatusOK, folderOKBody(r))
	})
	_, _ = esc.CreateFolder(ctx, "a/b", map[string]any{"identifier": "x", "title": "T"})
	_, _ = esc.UpdateFolder(ctx, "a/b", "c d", map[string]any{"title": "T"})
	_ = esc.DeleteFolder(ctx, "a/b", "c/d")
	want := []string{"/v1/sidebars/a%2Fb/folders", "/v1/sidebars/a%2Fb/folders/c%20d", "/v1/sidebars/a%2Fb/folders/c%2Fd"}
	got := rec.all()
	if len(got) != 3 {
		t.Fatalf("requests = %+v", got)
	}
	for i, w := range want {
		if got[i].URI != w {
			t.Errorf("request %d URI = %s, want %s", i, got[i].URI, w)
		}
	}
}

// TestFolderClient_GetFolderFromSidebar pins the observed shape of GET /v1/sidebars/{sidebar}: pages and
// folders share the item list, unset keys are omitted.
func TestFolderClient_GetFolderFromSidebar(t *testing.T) {
	ctx := context.Background()
	body := folderSidebarBody
	c, rec := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		folderWriteJSON(w, http.StatusOK, body)
	})

	b, err := c.GetFolder(ctx, "catalog", "folder-b")
	if err != nil {
		t.Fatal(err)
	}
	if b.Identifier != "folder-b" || b.Title != "Folder B" || b.Parent == nil || *b.Parent != "folder-a" || b.After == nil || *b.After != "folder-a" || b.Icon == nil || *b.Icon != "Folder" {
		t.Errorf("folder-b = %+v", b)
	}
	// A page with the same identifier is ignored, and unset keys are nil.
	a, err := c.GetFolder(ctx, "catalog", "folder-a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Title != "Folder A" || a.Parent != nil || a.After != nil || a.Icon != nil {
		t.Errorf("folder-a = %+v, want the folder and no optional values", a)
	}
	if rec.all()[0].URI != "/v1/sidebars/catalog" || rec.all()[0].Method != http.MethodGet {
		t.Errorf("request = %+v", rec.all()[0])
	}
	// An empty sidebar name means the catalog sidebar.
	if _, err := c.GetFolderFresh(ctx, "", "folder-a"); err != nil {
		t.Fatal(err)
	}
	if got := rec.all()[len(rec.all())-1].URI; got != "/v1/sidebars/catalog" {
		t.Errorf("default sidebar URI = %s", got)
	}

	if _, err := c.GetFolderFresh(ctx, "catalog", "missing"); !errors.Is(err, portclient.ErrNotFound) || portclient.IsFolderSidebarMissing(err) {
		t.Errorf("absent folder = %v, want ErrNotFound that is not a missing sidebar", err)
	}

	body = `{"ok":true,"sidebar":{"identifier":"catalog","items":[
	  {"sidebarType":"folder","identifier":"dup","title":"One"},{"sidebarType":"folder","identifier":"dup","title":"Two"}]}}`
	if _, err := c.GetFolderFresh(ctx, "catalog", "dup"); !errors.Is(err, portclient.ErrFolderDuplicate) {
		t.Errorf("duplicate folders = %v, want ErrFolderDuplicate", err)
	}

	body = `{"ok":false}`
	if _, err := c.GetFolderFresh(ctx, "catalog", "folder-a"); err == nil || errors.Is(err, portclient.ErrNotFound) {
		t.Errorf("ok:false = %v, want an error that is not ErrNotFound", err)
	}

	missing, _ := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		folderWriteJSON(w, http.StatusNotFound, `{"ok":false,"error":"not_found","message":"sidebar not found"}`)
	})
	if _, err := missing.GetFolder(ctx, "nope", "x"); !errors.Is(err, portclient.ErrNotFound) || !portclient.IsFolderSidebarMissing(err) {
		t.Errorf("sidebar 404 = %v, want ErrNotFound for the sidebar", err)
	}
}

// TestFolderSidebarCache: reads share one GET; every write and every bypassing read refreshes; a fetch that
// started before a write is not stored; clients never share entries.
func TestFolderSidebarCache(t *testing.T) {
	ctx := context.Background()
	handler := func(w http.ResponseWriter, r *http.Request) { folderWriteJSON(w, http.StatusOK, folderOKBody(r)) }

	t.Run("a-two-reads-one-get", func(t *testing.T) {
		c, rec := newFolderTestClient(t, handler)
		for range 2 {
			if _, err := c.GetFolder(ctx, "catalog", "folder-b"); err != nil {
				t.Fatal(err)
			}
		}
		if got := rec.count(http.MethodGet); got != 1 {
			t.Fatalf("GETs = %d, want 1", got)
		}
	})

	t.Run("b-write-invalidates", func(t *testing.T) {
		c, rec := newFolderTestClient(t, handler)
		_, _ = c.GetFolder(ctx, "catalog", "folder-b")
		if _, err := c.UpdateFolder(ctx, "catalog", "folder-b", map[string]any{"title": "N"}); err != nil {
			t.Fatal(err)
		}
		_, _ = c.GetFolder(ctx, "catalog", "folder-b")
		if got := rec.count(http.MethodGet); got != 2 {
			t.Fatalf("GETs = %d, want 2 (one before and one after the write)", got)
		}
	})

	t.Run("c-read-started-before-a-write", func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var gets atomic.Int32
		c, rec := newFolderTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && gets.Add(1) == 1 {
				close(started)
				<-release
				folderWriteJSON(w, http.StatusOK, `{"ok":true,"sidebar":{"identifier":"catalog","items":[]}}`)
				return
			}
			folderWriteJSON(w, http.StatusOK, folderOKBody(r))
		})
		done := make(chan error, 1)
		go func() {
			_, err := c.GetFolder(ctx, "catalog", "folder-b")
			done <- err
		}()
		<-started
		if _, err := c.CreateFolder(ctx, "catalog", map[string]any{"identifier": "folder-b", "title": "Folder B"}); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; !errors.Is(err, portclient.ErrNotFound) {
			t.Fatalf("the read that started before the write saw %v, want the old sidebar", err)
		}
		if _, err := c.GetFolder(ctx, "catalog", "folder-b"); err != nil {
			t.Fatalf("the next read must GET again and see the folder: %v", err)
		}
		if got := rec.count(http.MethodGet); got != 2 {
			t.Fatalf("GETs = %d, want 2", got)
		}
	})

	t.Run("d-clients-never-share", func(t *testing.T) {
		var gets atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gets.Add(1)
			folderWriteJSON(w, http.StatusOK, folderOKBody(r))
		}))
		t.Cleanup(srv.Close)
		one := portclient.NewClient(srv.URL, "", "", "t")
		two := portclient.NewClient(srv.URL, "", "", "t")
		_, _ = one.GetFolder(ctx, "catalog", "folder-b")
		_, _ = two.GetFolder(ctx, "catalog", "folder-b")
		_, _ = one.GetFolder(ctx, "catalog", "folder-b")
		if got := gets.Load(); got != 2 {
			t.Fatalf("GETs = %d, want 2 (one per client)", got)
		}
	})

	t.Run("e-fresh-reads-always-get", func(t *testing.T) {
		c, rec := newFolderTestClient(t, handler)
		for range 2 {
			if _, err := c.GetFolderFresh(ctx, "catalog", "folder-b"); err != nil {
				t.Fatal(err)
			}
		}
		if got := rec.count(http.MethodGet); got != 2 {
			t.Fatalf("GETs = %d, want 2", got)
		}
		// The fresh read refreshed the entry: the next cached read needs no GET.
		_, _ = c.GetFolder(ctx, "catalog", "folder-b")
		if got := rec.count(http.MethodGet); got != 2 {
			t.Fatalf("GETs = %d, want the cached read to reuse the fresh one", got)
		}
	})
}

// TestFolderClient_WaitFolderSettled: the wait reads without the cache until the folder is settled, treats a
// folder that is not listed yet as unsettled, and a sidebar 404 as an error.
func TestFolderClient_WaitFolderSettled(t *testing.T) {
	ctx := context.Background()
	portclient.SetFolderRetryForTest(t, time.Millisecond, func(context.Context, time.Duration) error { return nil })
	oldWait, oldInterval := portclient.FolderSettleMaxWait, portclient.FolderSettleInterval
	portclient.FolderSettleMaxWait, portclient.FolderSettleInterval = 200*time.Millisecond, time.Millisecond
	t.Cleanup(func() { portclient.FolderSettleMaxWait, portclient.FolderSettleInterval = oldWait, oldInterval })

	var gets atomic.Int32
	c, _ := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if gets.Add(1) < 3 {
			folderWriteJSON(w, http.StatusOK, `{"ok":true,"sidebar":{"identifier":"catalog","items":[]}}`)
			return
		}
		folderWriteJSON(w, http.StatusOK, folderSidebarBody)
	})
	got, err := c.WaitFolderSettled(ctx, "catalog", "folder-b", func(f *portclient.Folder) bool { return f.Title == "Folder B" })
	if err != nil || got == nil || got.Title != "Folder B" {
		t.Fatalf("WaitFolderSettled = %+v, %v", got, err)
	}

	last, err := c.WaitFolderSettled(ctx, "catalog", "folder-b", func(*portclient.Folder) bool { return false })
	if !errors.Is(err, portclient.ErrFolderNotSettled) || last == nil {
		t.Fatalf("timeout = %+v, %v, want ErrFolderNotSettled with the last folder", last, err)
	}

	gone, _ := newFolderTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		folderWriteJSON(w, http.StatusNotFound, `{"ok":false,"message":"sidebar not found"}`)
	})
	if _, err := gone.WaitFolderSettled(ctx, "nope", "x", func(*portclient.Folder) bool { return true }); !portclient.IsFolderSidebarMissing(err) {
		t.Fatalf("sidebar 404 = %v, want the error", err)
	}
}
