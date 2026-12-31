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

const blueprintPermissionsTestSuccess = `{"ok":true,"permissions":{"entities":{"register":{"users":[],"roles":["Admin"],"teams":[],"ownedByTeam":false}}}}`

func newBlueprintPermissionsTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "id", "secret", "static-token"), &calls
}

func TestBlueprintPermissionsClient_retries429(t *testing.T) {
	t.Run("with Retry-After header", func(t *testing.T) {
		var attempts atomic.Int32
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ok":false,"error":"rate_limited","message":"slow down"}`))
				return
			}
			_, _ = w.Write([]byte(blueprintPermissionsTestSuccess))
		})

		document, err := c.GetBlueprintPermissions(context.Background(), "bp")
		if err != nil {
			t.Fatalf("GetBlueprintPermissions: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected the 429 to be replayed once, got %d requests", calls.Load())
		}
		if document.Entities.Register == nil || document.Entities.Register.Roles[0] != "Admin" {
			t.Fatalf("unexpected document: %+v", document)
		}
	})

	t.Run("without rate limit headers", func(t *testing.T) {
		var attempts atomic.Int32
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(blueprintPermissionsTestSuccess))
		})

		start := time.Now()
		if _, err := c.GetBlueprintPermissions(context.Background(), "bp"); err != nil {
			t.Fatalf("GetBlueprintPermissions: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected the 429 to be replayed once, got %d requests", calls.Load())
		}
		if time.Since(start) < blueprintPermissionsBaseBackoff/2 {
			t.Fatalf("expected a backoff before the replay, waited %s", time.Since(start))
		}
	})

	t.Run("PATCH body survives the replay", func(t *testing.T) {
		var bodies []string
		c, _ := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			if len(bodies) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		})

		if err := c.PatchBlueprintPermissions(context.Background(), "bp", &BlueprintPermissionsDocument{}); err != nil {
			t.Fatalf("PatchBlueprintPermissions: %v", err)
		}
		if len(bodies) != 2 || bodies[0] == "" || bodies[0] != bodies[1] {
			t.Fatalf("expected the same non-empty body twice, got %q", bodies)
		}
	})

	t.Run("gives up after the attempt budget", func(t *testing.T) {
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := c.GetBlueprintPermissions(context.Background(), "bp")
		var apiErr *BlueprintPermissionsError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected a 429 error, got %v", err)
		}
		if calls.Load() != blueprintPermissionsMaxRateLimitAttempts {
			t.Fatalf("expected %d requests, got %d", blueprintPermissionsMaxRateLimitAttempts, calls.Load())
		}
	})
}

func TestBlueprintPermissionsClient_patchBody(t *testing.T) {
	var method, rawQuery, body string
	c, _ := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, rawQuery = r.Method, r.URL.RawQuery
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	document := &BlueprintPermissionsDocument{Entities: BlueprintPermissionsEntitiesDocument{
		Register: &BlueprintPermissionsAssignee{Roles: []string{"Member"}},
	}}
	if err := c.PatchBlueprintPermissions(context.Background(), "team:platform/bp", document); err != nil {
		t.Fatalf("PatchBlueprintPermissions: %v", err)
	}
	if method != http.MethodPatch || rawQuery != "" {
		t.Fatalf("expected a bare PATCH, got %s ?%s", method, rawQuery)
	}

	var decoded map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decoding body %q: %v", body, err)
	}
	entities := decoded["entities"]
	for _, key := range []string{"register", "updateProperties", "updateRelations"} {
		if _, ok := entities[key]; !ok {
			t.Fatalf("body %s is missing %q", body, key)
		}
	}
	for _, key := range []string{"read", "readProperties", "unregister", "update"} {
		if _, ok := entities[key]; ok {
			t.Fatalf("body %s must not carry %q", body, key)
		}
	}
	if string(entities["updateProperties"]) != "{}" || string(entities["updateRelations"]) != "{}" {
		t.Fatalf("empty maps must be sent as {}: %s", body)
	}
	var register BlueprintPermissionsAssignee
	if err := json.Unmarshal(entities["register"], &register); err != nil {
		t.Fatalf("decoding register: %v", err)
	}
	if register.Users == nil || register.Teams == nil || len(register.Roles) != 1 {
		t.Fatalf("empty lists must be sent as [] not null: %s", entities["register"])
	}
}

func TestBlueprintPermissionsClient_pathEscapesIdentifier(t *testing.T) {
	var escaped string
	c, _ := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		escaped = r.URL.EscapedPath()
		_, _ = w.Write([]byte(blueprintPermissionsTestSuccess))
	})
	if _, err := c.GetBlueprintPermissions(context.Background(), "team:a/b"); err != nil {
		t.Fatalf("GetBlueprintPermissions: %v", err)
	}
	if escaped != "/v1/blueprints/team:a%2Fb/permissions" {
		t.Fatalf("unexpected escaped path %q", escaped)
	}
}

func TestBlueprintPermissionsClient_notFoundAndLag(t *testing.T) {
	t.Run("a plain read never retries 404", func(t *testing.T) {
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_found","message":"no blueprint"}`))
		})
		_, err := c.GetBlueprintPermissions(context.Background(), "gone")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected one request, got %d", calls.Load())
		}
	})

	t.Run("the post-write read tolerates a short 404 lag", func(t *testing.T) {
		var attempts atomic.Int32
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(blueprintPermissionsTestSuccess))
		})
		if _, err := c.GetBlueprintPermissionsAfterWrite(context.Background(), "new"); err != nil {
			t.Fatalf("GetBlueprintPermissionsAfterWrite: %v", err)
		}
		if calls.Load() != 3 {
			t.Fatalf("expected 3 requests, got %d", calls.Load())
		}
	})

	t.Run("a PATCH retries ok=false and then reports the error", func(t *testing.T) {
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"ok":false,"error":"not_ready","message":"permissions not ready"}`))
		})
		err := c.PatchBlueprintPermissions(context.Background(), "new", &BlueprintPermissionsDocument{})
		var apiErr *BlueprintPermissionsError
		if !errors.As(err, &apiErr) || apiErr.Message != "permissions not ready" {
			t.Fatalf("expected the ok=false message, got %v", err)
		}
		if calls.Load() != blueprintPermissionsMaxLagAttempts {
			t.Fatalf("expected %d requests, got %d", blueprintPermissionsMaxLagAttempts, calls.Load())
		}
	})

	t.Run("a 422 is not retried and carries the status and trace id", func(t *testing.T) {
		c, calls := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Trace-Id", "trace-1")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"bad key"}`))
		})
		err := c.PatchBlueprintPermissions(context.Background(), "bp", &BlueprintPermissionsDocument{})
		var apiErr *BlueprintPermissionsError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity || apiErr.TraceID != "trace-1" {
			t.Fatalf("unexpected error %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected one request, got %d", calls.Load())
		}
	})
}

func TestBlueprintPermissionsClient_decodesDefensively(t *testing.T) {
	c, _ := newBlueprintPermissionsTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"permissions":{"entities":{"read":{"users":null,"policy":{"combinator":"and","rules":[]}},"readProperties":{"p":{"roles":["Admin"]}}}}}`))
	})
	document, err := c.GetBlueprintPermissions(context.Background(), "bp")
	if err != nil {
		t.Fatalf("a response without ok must decode: %v", err)
	}
	if document.Entities.Read == nil || document.Entities.Register != nil {
		t.Fatalf("unexpected document %+v", document)
	}
	if _, ok := document.Entities.ReadProperties["p"]; !ok {
		t.Fatalf("readProperties not decoded: %+v", document.Entities.ReadProperties)
	}
}
