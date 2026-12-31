// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // httptest only
		},
	}
}

func TestCreateBlueprintConflict(t *testing.T) {
	t.Parallel()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/access_token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"accessToken":"tok","expiresIn":3600}`)
		case "/v1/blueprints":
			w.Header().Set("X-Trace-Id", "trace-abc")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"ok":false,"message":"already exists"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	c, err := New(Config{BaseURL: server.URL, ClientID: "id", ClientSecret: "secret", HTTPClient: testHTTPClient()})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	_, err = c.CreateBlueprint(context.Background(), Blueprint{
		Identifier: "svc",
		Title:      "Service",
		Schema:     json.RawMessage(`{"properties":{}}`),
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if !strings.Contains(err.Error(), "trace-abc") {
		t.Fatalf("expected trace id in error, got %v", err)
	}
}

func TestDeleteBlueprintDefaultNoCascade(t *testing.T) {
	t.Parallel()

	var deleteQuery string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/auth/access_token":
			_, _ = io.WriteString(w, `{"ok":true,"accessToken":"tok","expiresIn":3600}`)
		case strings.HasPrefix(r.URL.Path, "/v1/blueprints/"):
			deleteQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	c, err := New(Config{BaseURL: server.URL, ClientID: "id", ClientSecret: "secret", HTTPClient: testHTTPClient()})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	if err := c.DeleteBlueprint(context.Background(), "svc", false); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if deleteQuery != "" {
		t.Fatalf("expected no delete_actions query by default, got %q", deleteQuery)
	}
}

func TestEncodeIdentifierAllowsSlashAndColon(t *testing.T) {
	t.Parallel()

	got := EncodeIdentifier("team:foo/bar")
	if got != "team:foo%2Fbar" {
		t.Fatalf("unexpected encoding: %q", got)
	}
}
