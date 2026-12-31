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

func organizationSecretTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	prev := organizationSecretBackoffBase
	organizationSecretBackoffBase = time.Millisecond
	t.Cleanup(func() { organizationSecretBackoffBase = prev })
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token")
}

func organizationSecretCall(c *Client, method string) error {
	ctx := context.Background()
	switch method {
	case http.MethodPost:
		return c.CreateOrganizationSecret(ctx, OrganizationSecretCreateRequest{SecretName: "example", SecretValue: "v"})
	case http.MethodGet:
		_, err := c.GetOrganizationSecret(ctx, "example")
		return err
	case http.MethodPatch:
		v := "v"
		return c.UpdateOrganizationSecret(ctx, "example", OrganizationSecretUpdateRequest{SecretValue: &v})
	default:
		return c.DeleteOrganizationSecret(ctx, "example")
	}
}

const organizationSecretGetBody = `{"ok":true,"secret":{"secretName":"example","description":"d","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z"}}`

func TestOrganizationSecretClient_Retry429(t *testing.T) {
	headers := map[string]map[string]string{
		"retry-after-0": {"Retry-After": "0"},
		"ratelimit-0":   {"X-Ratelimit-Reset": "0"},
		"no-headers":    {},
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
		for name, hdr := range headers {
			t.Run(method+"/"+name, func(t *testing.T) {
				var calls atomic.Int32
				c := organizationSecretTestClient(t, func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) == 1 {
						for k, v := range hdr {
							w.Header().Set(k, v)
						}
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					_, _ = w.Write([]byte(organizationSecretGetBody))
				})
				if err := organizationSecretCall(c, method); err != nil {
					t.Fatalf("call: %v", err)
				}
				if got := calls.Load(); got != 2 {
					t.Fatalf("requests = %d, want 2", got)
				}
			})
		}
	}

	t.Run("bounded", func(t *testing.T) {
		var calls atomic.Int32
		c := organizationSecretTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		})
		err := organizationSecretCall(c, http.MethodPost)
		var apiErr *OrganizationSecretAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("err = %v, want a 429 API error", err)
		}
		if got := calls.Load(); got != organizationSecretMaxAttempts {
			t.Fatalf("requests = %d, want %d", got, organizationSecretMaxAttempts)
		}
	})
}

func TestOrganizationSecretClient_NoReplayOn5xx(t *testing.T) {
	for _, tc := range []struct {
		method string
		status int
	}{{http.MethodPost, 500}, {http.MethodPatch, 502}} {
		t.Run(tc.method, func(t *testing.T) {
			var calls atomic.Int32
			c := organizationSecretTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"ok":false,"message":"boom"}`))
			})
			err := organizationSecretCall(c, tc.method)
			var apiErr *OrganizationSecretAPIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status || apiErr.Message != "boom" {
				t.Fatalf("err = %v, want API error %d boom", err, tc.status)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("requests = %d, want exactly 1 (a write is never replayed after a 5xx)", got)
			}
		})
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			var calls atomic.Int32
			c := organizationSecretTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte(organizationSecretGetBody))
			})
			if err := organizationSecretCall(c, method); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("requests = %d, want 2", got)
			}
		})
	}
}

func TestOrganizationSecretClient_TypedErrors(t *testing.T) {
	c := organizationSecretTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-1")
		switch r.URL.Path {
		case organizationSecretsPath + "/missing":
			w.WriteHeader(http.StatusNotFound)
		case organizationSecretsPath + "/conflict":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"ok":false,"message":"already exists"}`))
		case organizationSecretsPath + "/big":
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		default:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"secretValue is bad"}`))
		}
	})
	ctx := context.Background()

	if _, err := c.GetOrganizationSecret(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: err = %v, want ErrNotFound", err)
	}
	if _, err := c.GetOrganizationSecret(ctx, "conflict"); !errors.Is(err, ErrConflict) {
		t.Fatalf("409: err = %v, want ErrConflict", err)
	}
	var apiErr *OrganizationSecretAPIError
	_, err := c.GetOrganizationSecret(ctx, "big")
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 413 || apiErr.Message != "HTTP 413" || apiErr.TraceID != "trace-1" {
		t.Fatalf("413: err = %v, want status 413 with fallback message and trace id", err)
	}
	err = c.UpdateOrganizationSecret(ctx, "other", OrganizationSecretUpdateRequest{})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 422 || apiErr.Message != "secretValue is bad" || apiErr.TraceID != "trace-1" {
		t.Fatalf("422: err = %v, want status 422, Port message and trace id", err)
	}
	if err := c.DeleteOrganizationSecret(ctx, "missing"); err != nil {
		t.Fatalf("delete 404 = %v, want nil", err)
	}
}

func TestOrganizationSecretClient_RequestShape(t *testing.T) {
	type seen struct {
		method, rawPath, query string
		body                   map[string]any
		contentType            string
	}
	var got []seen
	c := organizationSecretTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s := seen{method: r.Method, rawPath: r.URL.EscapedPath(), query: r.URL.RawQuery, contentType: r.Header.Get("Content-Type")}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &s.body)
		}
		got = append(got, s)
		_, _ = w.Write([]byte(organizationSecretGetBody))
	})
	ctx := context.Background()
	desc := "d"
	empty := ""
	val := "v"

	_ = c.CreateOrganizationSecret(ctx, OrganizationSecretCreateRequest{SecretName: "n", SecretValue: "v"})
	_ = c.CreateOrganizationSecret(ctx, OrganizationSecretCreateRequest{SecretName: "n", SecretValue: "v", Description: &desc})
	_ = c.UpdateOrganizationSecret(ctx, "a b", OrganizationSecretUpdateRequest{Description: &empty})
	_ = c.UpdateOrganizationSecret(ctx, "n", OrganizationSecretUpdateRequest{SecretValue: &val})

	keys := func(m map[string]any) map[string]bool {
		out := map[string]bool{}
		for k := range m {
			out[k] = true
		}
		return out
	}
	if g := got[0]; g.method != "POST" || g.rawPath != "/v1/organization/secrets" || g.query != "" || len(keys(g.body)) != 2 || !keys(g.body)["secretName"] || !keys(g.body)["secretValue"] {
		t.Fatalf("create = %+v", g)
	}
	if g := got[1]; len(keys(g.body)) != 3 || g.body["description"] != "d" {
		t.Fatalf("create with description = %+v", g)
	}
	if g := got[2]; g.method != "PATCH" || g.rawPath != "/v1/organization/secrets/a%20b" || g.query != "" {
		t.Fatalf("patch path = %+v", g)
	}
	if v, ok := got[2].body["description"]; !ok || v != "" || len(got[2].body) != 1 {
		t.Fatalf("explicit empty description must be sent alone, got %+v", got[2].body)
	}
	if _, ok := got[3].body["secretName"]; ok || len(got[3].body) != 1 || got[3].body["secretValue"] != "v" {
		t.Fatalf("patch body = %+v", got[3].body)
	}
	for _, g := range got {
		if g.contentType != "application/json" {
			t.Fatalf("content type = %q", g.contentType)
		}
	}
}

func TestOrganizationSecretClient_ContextBounded(t *testing.T) {
	var calls atomic.Int32
	c := organizationSecretTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.CreateOrganizationSecret(ctx, OrganizationSecretCreateRequest{SecretName: "n", SecretValue: "v"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline", err)
	}
	if calls.Load() != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("requests = %d after %s, want 1 request and no long wait", calls.Load(), time.Since(start))
	}
}

func TestOrganizationSecretClient_DefensiveDecode(t *testing.T) {
	for name, body := range map[string]string{
		"ok-only":   `{"ok":true}`,
		"ok-secret": organizationSecretGetBody,
		"empty":     "",
	} {
		t.Run(name, func(t *testing.T) {
			c := organizationSecretTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
			if err := organizationSecretCall(c, http.MethodPost); err != nil {
				t.Fatalf("POST: %v", err)
			}
			if err := organizationSecretCall(c, http.MethodPatch); err != nil {
				t.Fatalf("PATCH: %v", err)
			}
			if err := organizationSecretCall(c, http.MethodDelete); err != nil {
				t.Fatalf("DELETE: %v", err)
			}
		})
	}
	c := organizationSecretTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) })
	if _, err := c.GetOrganizationSecret(context.Background(), "n"); err == nil {
		t.Fatal("GET without a secret object must fail clearly")
	}
}

func TestOrganizationSecretClient_ReauthenticatesOnce(t *testing.T) {
	var auths, calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/access_token" {
			auths.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"accessToken":"tok","expiresIn":3600}`))
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(organizationSecretGetBody))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "id", "secret", "")
	if _, err := c.GetOrganizationSecret(context.Background(), "example"); err != nil {
		t.Fatalf("GET: %v", err)
	}
	if auths.Load() != 2 || calls.Load() != 2 {
		t.Fatalf("auths = %d, calls = %d, want 2 and 2", auths.Load(), calls.Load())
	}
}
