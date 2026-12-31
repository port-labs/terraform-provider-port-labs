// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const blueprintExtensionTestBlueprintJSON = `{"ok":true,"blueprint":{"identifier":"_user","schema":{"properties":{"age":{"type":"number"}},"required":["age"]},"relations":{"team":{"target":"_team","many":false,"required":false}},"mirrorProperties":{},"calculationProperties":{},"includeInGlobalSearch":true}}`

func newBlueprintExtensionTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	blueprintExtensionBackoffBase = time.Millisecond
	blueprintExtensionBackoffCap = 20 * time.Millisecond
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token")
}

func TestBlueprintExtensionClient_retries429(t *testing.T) {
	for name, headers := range map[string]map[string]string{
		"without headers":    {},
		"with Retry-After":   {"Retry-After": "0"},
		"with ratelimit key": {"X-Ratelimit-Reset": "0"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := newBlueprintExtensionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					for k, v := range headers {
						w.Header().Set(k, v)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"ok":false,"error":"rate_limited","message":"slow down"}`)
					return
				}
				_, _ = io.WriteString(w, blueprintExtensionTestBlueprintJSON)
			})

			bp, err := client.PatchBlueprintExtensionBlueprint(context.Background(), "_user", map[string]any{"includeInGlobalSearch": true})
			if err != nil {
				t.Fatalf("PATCH after a 429: %v", err)
			}
			if calls.Load() != 2 {
				t.Fatalf("expected 1 retry (2 calls), got %d", calls.Load())
			}
			if bp.Identifier != "_user" {
				t.Fatalf("unexpected blueprint %+v", bp)
			}
		})
	}
}

func TestBlueprintExtensionClient_retriesServerErrorsOnlyForIdempotentCalls(t *testing.T) {
	var calls atomic.Int32
	client := newBlueprintExtensionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, blueprintExtensionTestBlueprintJSON)
	})
	if _, err := client.GetBlueprintExtensionBlueprint(context.Background(), "_user"); err != nil {
		t.Fatalf("GET after two 502s: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 calls, got %d", calls.Load())
	}
}

func TestBlueprintExtensionClient_notFoundAndErrorEnvelope(t *testing.T) {
	client := newBlueprintExtensionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-123")
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"blueprint missing"}`)
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"ok":false,"error":"invalid_request","message":"relations.team.target is required"}`)
	})

	_, err := client.GetBlueprintExtensionBlueprint(context.Background(), "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 must satisfy ErrNotFound, got %v", err)
	}

	_, err = client.PatchBlueprintExtensionBlueprint(context.Background(), "_user", map[string]any{"relations": map[string]any{"team": map[string]any{}}})
	var apiErr *BlueprintExtensionAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected BlueprintExtensionAPIError, got %T %v", err, err)
	}
	if apiErr.Status != http.StatusUnprocessableEntity || apiErr.TraceID != "trace-123" || apiErr.Message == "" {
		t.Fatalf("unexpected error %+v", apiErr)
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatal("422 must not satisfy ErrNotFound")
	}
}

func TestBlueprintExtensionClient_decodeAndPathEscaping(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	client := newBlueprintExtensionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.EscapedPath(), r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = io.WriteString(w, blueprintExtensionTestBlueprintJSON)
	})

	bp, err := client.PatchBlueprintExtensionBlueprint(context.Background(), "team:platform/x", map[string]any{"relations": map[string]any{"old": nil}})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPatch || gotPath != "/v1/blueprints/team:platform%2Fx" {
		t.Fatalf("unexpected request %s %s", gotMethod, gotPath)
	}
	if rel, ok := gotBody["relations"].(map[string]any); !ok || rel["old"] != nil {
		t.Fatalf("null removal form lost: %v", gotBody)
	}
	if len(bp.Properties) != 1 || len(bp.Required) != 1 || len(bp.Relations) != 1 || bp.IncludeInGlobalSearch == nil || !*bp.IncludeInGlobalSearch {
		t.Fatalf("unexpected decode %+v", bp)
	}
	if len(bp.MirrorProperties) != 0 || bp.CalculationProperties == nil {
		t.Fatalf("empty sections must decode to empty maps: %+v", bp)
	}
}

func TestBlueprintExtensionClient_structureNotFoundIsNoProtectedKeys(t *testing.T) {
	client := newBlueprintExtensionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/blueprints/system/fixture/structure" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	})
	if _, err := client.GetBlueprintExtensionStructure(context.Background(), "fixture"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
