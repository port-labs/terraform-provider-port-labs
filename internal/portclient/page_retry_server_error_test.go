// SPDX-License-Identifier: MPL-2.0

package portclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func pageServerErrorServer(t *testing.T, calls *atomic.Int32) *portclient.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	return portclient.NewClient(server.URL, "", "", "test-token")
}

// A write that may have reached Port is never replayed after a 5xx; reads and
// deletes are retried up to the bound.
func TestPageServerErrorRetries(t *testing.T) {
	tests := []struct {
		method string
		want   int32
		call   func(*portclient.Client) error
	}{
		{"POST", 1, func(c *portclient.Client) error {
			_, err := c.CreatePage(context.Background(), map[string]any{"identifier": "example", "type": "dashboard"})
			return err
		}},
		{"PATCH", 1, func(c *portclient.Client) error {
			_, err := c.PatchPage(context.Background(), "example", map[string]any{"title": "Example"})
			return err
		}},
		{"GET", 4, func(c *portclient.Client) error {
			_, err := c.GetPage(context.Background(), "example")
			return err
		}},
		{"DELETE", 4, func(c *portclient.Client) error { return c.DeletePage(context.Background(), "example") }},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			var calls atomic.Int32
			client := pageServerErrorServer(t, &calls)
			if err := tt.call(client); err == nil {
				t.Fatal("expected the 503 to be returned")
			}
			if calls.Load() != tt.want {
				t.Fatalf("requests = %d, want %d", calls.Load(), tt.want)
			}
		})
	}
}

func TestPageRetryStopsOnContextCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	client := portclient.NewClient(server.URL, "", "", "test-token")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := client.GetPage(ctx, "example"); err == nil {
		t.Fatal("expected the cancelled context to stop the retry")
	}
	if elapsed := time.Since(start); elapsed > time.Second || calls.Load() != 1 {
		t.Fatalf("retry did not stop on cancellation: elapsed=%s requests=%d", elapsed, calls.Load())
	}
}
