// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

// pagePermissionsTestSleeper records the waits instead of sleeping.
type pagePermissionsTestSleeper struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (s *pagePermissionsTestSleeper) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.waits = append(s.waits, d)
	s.mu.Unlock()
	return ctx.Err()
}

func testPagePermissionsInstall(t *testing.T) *pagePermissionsTestSleeper {
	t.Helper()
	s := &pagePermissionsTestSleeper{}
	oldSleep, oldBase := pagePermissionsSleep, pagePermissionsBaseDelay
	pagePermissionsSleep = s.sleep
	pagePermissionsBaseDelay = time.Second
	t.Cleanup(func() { pagePermissionsSleep, pagePermissionsBaseDelay = oldSleep, oldBase })
	return s
}

func testPagePermissionsClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token")
}

const testPagePermissionsOK = `{"ok":true,"permissions":{"read":{"roles":["Admin"]}}}`

func TestPagePermissionsClient_PatchBody(t *testing.T) {
	cases := map[string]struct {
		patch PagePermissionsPatch
		want  string
	}{
		"one list": {
			patch: PagePermissionsPatch{Read: &PagePermissionsScopePatch{Roles: PagePermissionsList([]string{"Admin"})}},
			want:  `{"read":{"roles":["Admin"]}}`,
		},
		"empty list is sent as an empty array": {
			patch: PagePermissionsPatch{Read: &PagePermissionsScopePatch{Users: PagePermissionsList(nil)}},
			want:  `{"read":{"users":[]}}`,
		},
		"two scopes": {
			patch: PagePermissionsPatch{
				Read:   &PagePermissionsScopePatch{Roles: PagePermissionsList([]string{"Member"})},
				Update: &PagePermissionsScopePatch{Teams: PagePermissionsList([]string{"example-team"}), Users: PagePermissionsList([]string{"user@example.com"})},
			},
			want: `{"read":{"roles":["Member"]},"update":{"users":["user@example.com"],"teams":["example-team"]}}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var gotBody string
			var gotMethod string
			c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotBody, gotMethod = string(raw), r.Method
				_, _ = w.Write([]byte(testPagePermissionsOK))
			})
			if _, err := c.PatchPagePermissions(context.Background(), "example-page", tc.patch); err != nil {
				t.Fatal(err)
			}
			if gotMethod != http.MethodPatch {
				t.Fatalf("method %s, want PATCH", gotMethod)
			}
			if gotBody != tc.want {
				t.Fatalf("body %s, want %s", gotBody, tc.want)
			}
		})
	}
}

func TestPagePermissionsClient_PatchEmpty(t *testing.T) {
	if !(PagePermissionsPatch{}).Empty() || !(PagePermissionsPatch{Read: &PagePermissionsScopePatch{}}).Empty() {
		t.Fatal("a patch without lists must be empty")
	}
	if (PagePermissionsPatch{Update: &PagePermissionsScopePatch{Teams: PagePermissionsList(nil)}}).Empty() {
		t.Fatal("a patch with an empty list must not be empty")
	}
}

func TestPagePermissionsClient_PathEscaping(t *testing.T) {
	for id, want := range map[string]string{
		"a/b:c=d": "/v1/pages/a%2Fb:c=d/permissions",
		"$home":   "/v1/pages/$home/permissions",
	} {
		var got string
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			got = r.URL.EscapedPath()
			_, _ = w.Write([]byte(testPagePermissionsOK))
		})
		if _, err := c.GetPagePermissions(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%q: escaped path %s, want %s", id, got, want)
		}
	}
}

func TestPagePermissionsClient_Retry429(t *testing.T) {
	headers := map[string]struct {
		set  map[string]string
		want time.Duration
	}{
		"Retry-After":       {map[string]string{"Retry-After": "1"}, time.Second},
		"x-ratelimit-reset": {map[string]string{"x-ratelimit-reset": "2"}, 2 * time.Second},
		"no headers":        {nil, time.Second},
	}
	for name, h := range headers {
		for _, method := range []string{http.MethodGet, http.MethodPatch} {
			t.Run(name+" "+method, func(t *testing.T) {
				sleeper := testPagePermissionsInstall(t)
				calls := 0
				var bodies []string
				c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					bodies = append(bodies, string(raw))
					calls++
					if calls == 1 {
						for k, v := range h.set {
							w.Header().Set(k, v)
						}
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					_, _ = w.Write([]byte(testPagePermissionsOK))
				})
				var err error
				if method == http.MethodGet {
					_, err = c.GetPagePermissions(context.Background(), "p")
				} else {
					_, err = c.PatchPagePermissions(context.Background(), "p", PagePermissionsPatch{Read: &PagePermissionsScopePatch{Roles: PagePermissionsList([]string{"Admin"})}})
				}
				if err != nil {
					t.Fatal(err)
				}
				if calls != 2 || len(sleeper.waits) != 1 || sleeper.waits[0] != h.want {
					t.Fatalf("calls %d, waits %v, want one wait of %s", calls, sleeper.waits, h.want)
				}
				if method == http.MethodPatch && (bodies[0] == "" || bodies[0] != bodies[1]) {
					t.Fatalf("the body must be identical on every attempt: %q", bodies)
				}
			})
		}
	}
}

func TestPagePermissionsClient_Retry429Exhausted(t *testing.T) {
	sleeper := testPagePermissionsInstall(t)
	calls := 0
	c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := c.GetPagePermissions(context.Background(), "p")
	var apiErr *PagePermissionsAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("want a 429 error, got %v", err)
	}
	if calls != pagePermissionsMax429Attempts {
		t.Fatalf("%d attempts, want %d", calls, pagePermissionsMax429Attempts)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	if !reflect.DeepEqual(sleeper.waits, want) {
		t.Fatalf("waits %v, want %v", sleeper.waits, want)
	}
}

func TestPagePermissionsClient_RetryWaitIsCapped(t *testing.T) {
	sleeper := testPagePermissionsInstall(t)
	calls := 0
	c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(testPagePermissionsOK))
	})
	if _, err := c.GetPagePermissions(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if len(sleeper.waits) != 1 || sleeper.waits[0] != pagePermissionsMaxWait {
		t.Fatalf("waits %v, want one of %s", sleeper.waits, pagePermissionsMaxWait)
	}
}

func TestPagePermissionsClient_RetryStopsWhenContextEnds(t *testing.T) {
	calls := 0
	c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithCancel(context.Background())
	old := pagePermissionsSleep
	pagePermissionsSleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return old(ctx, time.Hour)
	}
	t.Cleanup(func() { pagePermissionsSleep = old })
	_, err := c.GetPagePermissions(ctx, "p")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("%d calls, want 1", calls)
	}
}

func TestPagePermissionsClient_Retry5xx(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			sleeper := testPagePermissionsInstall(t)
			calls := 0
			c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(testPagePermissionsOK))
			})
			var err error
			if method == http.MethodGet {
				_, err = c.GetPagePermissions(context.Background(), "p")
			} else {
				_, err = c.PatchPagePermissions(context.Background(), "p", PagePermissionsPatch{})
			}
			if err != nil || calls != 2 || len(sleeper.waits) != 1 {
				t.Fatalf("err %v, calls %d, waits %v", err, calls, sleeper.waits)
			}
		})
	}
}

func TestPagePermissionsClient_Retry5xxExhausted(t *testing.T) {
	testPagePermissionsInstall(t)
	calls := 0
	c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := c.PatchPagePermissions(context.Background(), "p", PagePermissionsPatch{})
	var apiErr *PagePermissionsAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError || calls != pagePermissionsMax5xxAttempts {
		t.Fatalf("err %v after %d calls, want a 500 after %d", err, calls, pagePermissionsMax5xxAttempts)
	}
}

func TestPagePermissionsClient_RetryTransportError(t *testing.T) {
	testPagePermissionsInstall(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("no hijacker")
				return
			}
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		_, _ = w.Write([]byte(testPagePermissionsOK))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "", "", "static-token")
	if _, err := c.GetPagePermissions(context.Background(), "p"); err != nil || calls != 3 {
		t.Fatalf("err %v after %d calls, want success on the third", err, calls)
	}
	calls = -10
	if _, err := c.GetPagePermissions(context.Background(), "p"); err == nil {
		t.Fatal("a transport error that persists must fail after the bound")
	}
}

func TestPagePermissionsClient_Errors(t *testing.T) {
	t.Run("404 is ErrNotFound", func(t *testing.T) {
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})
		_, err := c.GetPagePermissions(context.Background(), "p")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("want ErrNotFound, got %v", err)
		}
	})
	t.Run("422 keeps message and trace id and ignores details", func(t *testing.T) {
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Trace-Id", "t")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"ok":false,"error":"x","message":"m","details":{"path":"read","message":"bad"}}`))
		})
		_, err := c.PatchPagePermissions(context.Background(), "p", PagePermissionsPatch{})
		var apiErr *PagePermissionsAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 422 || apiErr.Message != "m" || apiErr.TraceID != "t" {
			t.Fatalf("got %#v", err)
		}
		if errors.Is(err, ErrNotFound) {
			t.Fatal("a 422 is not a not-found")
		}
	})
	t.Run("unreadable body keeps the status", func(t *testing.T) {
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html>no</html>"))
		})
		_, err := c.GetPagePermissions(context.Background(), "p")
		var apiErr *PagePermissionsAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 403 || apiErr.Message != "" {
			t.Fatalf("got %#v", err)
		}
		if apiErr.Error() == "" {
			t.Fatal("the error text must name the status")
		}
	})
	t.Run("400 is not retried", func(t *testing.T) {
		calls := 0
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusBadRequest)
		})
		if _, err := c.PatchPagePermissions(context.Background(), "p", PagePermissionsPatch{}); err == nil || calls != 1 {
			t.Fatalf("err %v after %d calls", err, calls)
		}
	})
	t.Run("401 with client credentials refreshes the token once", func(t *testing.T) {
		tokens, calls := 0, 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/auth/access_token" {
				tokens++
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "accessToken": "token-" + string(rune('0'+tokens)), "expiresIn": 3600})
				return
			}
			calls++
			if r.Header.Get("Authorization") != "Bearer token-2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(testPagePermissionsOK))
		}))
		t.Cleanup(srv.Close)
		c := NewClient(srv.URL, "id", "secret", "")
		if _, err := c.GetPagePermissions(context.Background(), "p"); err != nil {
			t.Fatal(err)
		}
		if tokens != 2 || calls != 2 {
			t.Fatalf("tokens %d, calls %d, want 2 and 2", tokens, calls)
		}
	})
	t.Run("401 with a static token fails at once", func(t *testing.T) {
		calls := 0
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusUnauthorized)
		})
		if _, err := c.GetPagePermissions(context.Background(), "p"); err == nil || calls != 1 {
			t.Fatalf("err %v after %d calls", err, calls)
		}
	})
}

func TestPagePermissionsClient_Decode(t *testing.T) {
	cases := map[string]struct {
		body string
		want PagePermissions
	}{
		"no permissions":  {`{"ok":true}`, PagePermissions{}},
		"empty object":    {`{"ok":true,"permissions":{}}`, PagePermissions{}},
		"missing lists":   {`{"ok":true,"permissions":{"read":{"roles":["Admin"]}}}`, PagePermissions{Read: &PagePermissionsScope{Roles: []string{"Admin"}}}},
		"missing a scope": {`{"ok":true,"permissions":{"update":{}}}`, PagePermissions{Update: &PagePermissionsScope{}}},
		"full": {`{"ok":true,"permissions":{"read":{"users":["a@example.com"],"roles":["Admin"],"teams":["t"]},"update":{"users":[],"roles":["Member"],"teams":["u"]}}}`, PagePermissions{
			Read:   &PagePermissionsScope{Users: []string{"a@example.com"}, Roles: []string{"Admin"}, Teams: []string{"t"}},
			Update: &PagePermissionsScope{Users: []string{}, Roles: []string{"Member"}, Teams: []string{"u"}},
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})
			got, err := c.GetPagePermissions(context.Background(), "p")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*got, tc.want) {
				t.Fatalf("got %+v, want %+v", *got, tc.want)
			}
		})
	}
	t.Run("undecodable", func(t *testing.T) {
		c := testPagePermissionsClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not json"))
		})
		if _, err := c.GetPagePermissions(context.Background(), "p"); !errors.Is(err, ErrPagePermissionsResponse) {
			t.Fatalf("want ErrPagePermissionsResponse, got %v", err)
		}
	})
}
