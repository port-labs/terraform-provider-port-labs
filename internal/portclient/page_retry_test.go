// SPDX-License-Identifier: MPL-2.0

package portclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func TestPageRetryRateLimit(t *testing.T) {
	for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
		for _, header := range []string{"", "Retry-After", "X-RateLimit-Reset"} {
			t.Run(method+"/"+header, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != method {
						t.Errorf("method = %s, want %s", r.Method, method)
					}
					if calls.Add(1) == 1 {
						if header != "" {
							w.Header().Set(header, "0")
						}
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					_, _ = w.Write([]byte(`{"ok":true,"page":{"identifier":"example","type":"dashboard"}}`))
				}))
				t.Cleanup(server.Close)
				client := portclient.NewClient(server.URL, "", "", "test-token")
				var err error
				switch method {
				case "GET":
					_, err = client.GetPage(context.Background(), "example")
				case "POST":
					_, err = client.CreatePage(context.Background(), map[string]any{"identifier": "example", "type": "dashboard"})
				case "PATCH":
					_, err = client.PatchPage(context.Background(), "example", map[string]any{"title": "Example"})
				case "DELETE":
					err = client.DeletePage(context.Background(), "example")
				}
				if err != nil || calls.Load() != 2 {
					t.Fatalf("calls=%d, error=%v", calls.Load(), err)
				}
			})
		}
	}
}
