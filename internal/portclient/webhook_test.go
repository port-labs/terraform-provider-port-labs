// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func webhookTestServer(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "id", "secret", "static-token")
}

func fastWebhookBackoff(t *testing.T) {
	t.Helper()
	previous := webhookBackoffBase
	webhookBackoffBase = time.Millisecond
	t.Cleanup(func() { webhookBackoffBase = previous })
}

// TestWebhookClientRetries429 is V-A11a: a 429 is retried once for every method, with and without Retry-After.
func TestWebhookClientRetries429(t *testing.T) {
	fastWebhookBackoff(t)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
		for _, header := range []string{"Retry-After", "X-RateLimit-Reset", ""} {
			var calls atomic.Int32
			c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					if header != "" {
						w.Header().Set(header, "0")
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"integration":{"identifier":"h","title":"T"}}`))
			})
			var err error
			switch method {
			case http.MethodGet:
				_, err = c.GetWebhook(context.Background(), "h")
			case http.MethodPost:
				_, err = c.CreateWebhook(context.Background(), map[string]any{"title": "T"})
			case http.MethodPatch:
				err = c.UpdateWebhook(context.Background(), "h", map[string]any{"title": "T"})
			case http.MethodDelete:
				err = c.DeleteWebhook(context.Background(), "h")
			}
			if err != nil || calls.Load() != 2 {
				t.Fatalf("%s with header %q: err %v after %d calls", method, header, err, calls.Load())
			}
		}
	}
}

func TestWebhookClientServerErrorsAndAttempts(t *testing.T) {
	fastWebhookBackoff(t)
	var posts atomic.Int32
	c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := c.CreateWebhook(context.Background(), map[string]any{"title": "T"})
	var ambiguous *WebhookAmbiguousCreateError
	if !errors.As(err, &ambiguous) || posts.Load() != 1 {
		t.Fatalf("a POST that fails with 5xx is sent once and reported as ambiguous: %v after %d calls", err, posts.Load())
	}

	var gets atomic.Int32
	c = webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if gets.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"integration":{"identifier":"h","title":"T"}}`))
	})
	if _, err := c.GetWebhook(context.Background(), "h"); err != nil || gets.Load() != 3 {
		t.Fatalf("a GET that fails with 5xx is retried: %v after %d calls", err, gets.Load())
	}

	var always atomic.Int32
	c = webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		always.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	})
	if _, err := c.GetWebhook(context.Background(), "h"); err == nil || always.Load() != webhookMaxAttempts {
		t.Fatalf("attempts are bounded at %d: %v after %d calls", webhookMaxAttempts, err, always.Load())
	}
}

func TestWebhookClientContextCancelStopsRetries(t *testing.T) {
	previous := webhookBackoffBase
	webhookBackoffBase = time.Hour
	t.Cleanup(func() { webhookBackoffBase = previous })
	var calls atomic.Int32
	c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := c.GetWebhook(ctx, "h"); err == nil || time.Since(started) > 5*time.Second || calls.Load() != 1 {
		t.Fatalf("a retry that cannot finish before the deadline returns the error at once: %v after %d calls", err, calls.Load())
	}
}

func TestWebhookClientEnvelopes(t *testing.T) {
	cases := map[string]string{
		"integration": `{"ok":true,"integration":{"identifier":"a","title":"T","webhookKey":"k","url":"https://ingest/k","enabled":false,"mappings":[],"security":{"signatureHeaderName":"h"}}}`,
		"webhook":     `{"ok":true,"webhook":{"identifier":"a","title":"T","webhookKey":"k","url":"https://ingest/k","enabled":false}}`,
		"top level":   `{"ok":true,"identifier":"a","title":"T","webhookKey":"k","url":"https://ingest/k","enabled":false}`,
	}
	for name, body := range cases {
		c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
		hook, err := c.GetWebhook(context.Background(), "a")
		if err != nil || hook.Identifier != "a" || hook.Title != "T" || hook.WebhookKey == nil || *hook.WebhookKey != "k" || hook.Enabled == nil || *hook.Enabled {
			t.Fatalf("%s: %+v %v", name, hook, err)
		}
		id, err := c.CreateWebhook(context.Background(), map[string]any{"title": "T"})
		if err != nil || id != "a" {
			t.Fatalf("%s: create answered identifier %q, %v", name, id, err)
		}
	}
	for name, body := range map[string]string{"empty": "", "no object": `{"ok":true}`} {
		c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
		id, err := c.CreateWebhook(context.Background(), map[string]any{"title": "T"})
		if err != nil || id != "" {
			t.Fatalf("%s: a create answer without an identifier yields %q, %v", name, id, err)
		}
		if _, err := c.GetWebhook(context.Background(), "a"); err == nil {
			t.Fatalf("%s: a GET answer without a webhook is an error", name)
		}
	}
	c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":false}`)) })
	if err := c.UpdateWebhook(context.Background(), "a", map[string]any{"title": "T"}); err == nil {
		t.Fatal("ok:false on a write is an error")
	}
}

func TestWebhookClientErrorsCarryMessageAndTraceID(t *testing.T) {
	status := http.StatusUnprocessableEntity
	c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-7")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":false,"error":"invalid","message":"body/title too long","received":{"secret":"TOPSECRET"}}`))
	})
	for _, code := range []int{http.StatusUnauthorized, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity} {
		status = code
		err := c.UpdateWebhook(context.Background(), "a", map[string]any{"title": "T"})
		var apiErr *WebhookAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != code || !strings.Contains(err.Error(), "body/title too long") || !strings.Contains(err.Error(), "trace_id=trace-7") {
			t.Fatalf("status %d: %v", code, err)
		}
		if strings.Contains(err.Error(), "TOPSECRET") {
			t.Fatalf("status %d: an error never carries the response body: %v", code, err)
		}
	}
	status = http.StatusNotFound
	if _, err := c.GetWebhook(context.Background(), "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 must satisfy ErrNotFound: %v", err)
	}
	if err := c.DeleteWebhook(context.Background(), "a"); err != nil {
		t.Fatalf("deleting a missing webhook succeeds: %v", err)
	}
	status = http.StatusConflict
	if _, err := c.CreateWebhook(context.Background(), map[string]any{"title": "T"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("409 must satisfy ErrConflict: %v", err)
	}
}

func TestWebhookClientEscapesPathSegments(t *testing.T) {
	var path string
	c := webhookTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		_, _ = w.Write([]byte(`{"integration":{"identifier":"a/b","title":"T"}}`))
	})
	if _, err := c.GetWebhook(context.Background(), "a/b"); err != nil || path != "/v1/webhooks/a%2Fb" {
		t.Fatalf("path %q, %v", path, err)
	}
}

// TestWebhookClientSourceNeverLogsBodies reads the client source: no logging call may see a request or response body.
func TestWebhookClientSourceNeverLogsBodies(t *testing.T) {
	source, err := os.ReadFile("webhook.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"tflog.", "log.Print", "log.Fatal", "slog.", "fmt.Print", "fmt.Fprint(os."} {
		if strings.Contains(string(source), forbidden) {
			t.Fatalf("webhook.go must not log: found %q", forbidden)
		}
	}
}
