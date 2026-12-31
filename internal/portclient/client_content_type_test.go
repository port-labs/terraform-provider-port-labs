// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Port rejects a request that declares a JSON content type but has no body, for example adding a scorecard to a group.
func TestClientDo_contentTypeOnlyWithBody(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		method          string
		body            any
		wantContentType string
	}{
		"post without body":   {method: http.MethodPost, wantContentType: ""},
		"delete without body": {method: http.MethodDelete, wantContentType: ""},
		"post with body":      {method: http.MethodPost, body: map[string]any{"a": 1}, wantContentType: "application/json"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("Content-Type")
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()
			c := NewClient(srv.URL, "", "", "token")
			if _, err := c.Do(context.Background(), tc.method, "/v1/example", tc.body); err != nil {
				t.Fatalf("Do: %v", err)
			}
			if got != tc.wantContentType {
				t.Fatalf("Content-Type = %q, want %q", got, tc.wantContentType)
			}
		})
	}
}
