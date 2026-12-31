// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	saSentinelClientID     = "sentinel-client-id-7f3a"
	saSentinelClientSecret = "sentinel-client-secret-9c1e"
	saSentinelToken        = "sentinel-token-5d2b"
	saTestIdentifier       = "bot@serviceaccounts.getport.io"
)

type saSeen struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   string
}

type saRecorder struct {
	mu   sync.Mutex
	seen []saSeen
}

func (r *saRecorder) all() []saSeen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]saSeen(nil), r.seen...)
}

// lines returns "METHOD path" for every request, in order.
func (r *saRecorder) lines() []string {
	var out []string
	for _, s := range r.all() {
		out = append(out, s.Method+" "+s.Path)
	}
	return out
}

// newSATestClient serves handler behind a client with a static token and records every request. The retry base
// is shortened so retry tests do not wait.
func newSATestClient(t *testing.T, handler http.HandlerFunc) (*Client, *saRecorder) {
	t.Helper()
	oldBase := serviceAccountRetryBase
	serviceAccountRetryBase = time.Millisecond
	t.Cleanup(func() { serviceAccountRetryBase = oldBase })
	rec := &saRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		rec.mu.Lock()
		rec.seen = append(rec.seen, saSeen{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: string(body)})
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token"), rec
}

func saWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func saEntityJSON(identifier string) string {
	return `{"identifier":"` + identifier + `","title":"bot","team":["x"],"icon":"User","relations":{"jira_user":"j"},"properties":{"port_type":"Service Account","port_role":"Member","status":"Active","moderated_blueprints":["a"],"x_custom":"keep"}}`
}

func saCreateBody(identifier string) string {
	return `{"ok":true,"entity":` + saEntityJSON(identifier) + `,"additionalData":{"credentials":{"clientId":"` + saSentinelClientID + `","clientSecret":"` + saSentinelClientSecret + `"}}}`
}

func saTokenBody() string {
	return `{"ok":true,"accessToken":"` + saSentinelToken + `","expiresIn":86400,"tokenType":"Bearer"}`
}

func saNoSentinels(t *testing.T, label, text string) {
	t.Helper()
	for _, s := range []string{saSentinelClientID, saSentinelClientSecret, saSentinelToken} {
		if strings.Contains(text, s) {
			t.Errorf("%s contains the sentinel %q: %s", label, s, text)
		}
	}
}

// saNoSecrets fails when text holds the client secret or the access token. The client ID is not a secret
// and may appear where a value is returned on purpose.
func saNoSecrets(t *testing.T, label, text string) {
	t.Helper()
	for _, s := range []string{saSentinelClientSecret, saSentinelToken} {
		if strings.Contains(text, s) {
			t.Errorf("%s contains the sentinel %q: %s", label, s, text)
		}
	}
}

func TestServiceAccountClient_RequestShape(t *testing.T) {
	c, rec := newSATestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			saWriteJSON(w, http.StatusCreated, saCreateBody(saTestIdentifier))
			return
		}
		saWriteJSON(w, http.StatusOK, `{"ok":true,"entity":`+saEntityJSON(saTestIdentifier)+`}`)
	})
	ctx := context.Background()
	body := map[string]any{
		"identifier": saTestIdentifier,
		"title":      "bot",
		"properties": map[string]any{"port_type": ServiceAccountPortType, "status": "Active", "port_role": "Member"},
	}
	if _, err := c.CreateServiceAccount(ctx, body); err != nil {
		t.Fatal(err)
	}
	odd := "a/b@serviceaccounts.getport.io"
	if _, err := c.GetServiceAccount(ctx, odd); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PatchServiceAccount(ctx, odd, map[string]any{"title": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DisableServiceAccount(ctx, odd); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteServiceAccount(ctx, odd); err != nil {
		t.Fatal(err)
	}

	seen := rec.all()
	if len(seen) != 5 {
		t.Fatalf("want 5 requests, got %d: %v", len(seen), rec.lines())
	}
	want := []struct{ method, path, query string }{
		{"POST", "/v1/blueprints/_user/entities", "upsert=false"},
		{"GET", "/v1/blueprints/_user/entities/a%2Fb@serviceaccounts.getport.io", ""},
		{"PATCH", "/v1/blueprints/_user/entities/a%2Fb@serviceaccounts.getport.io", ""},
		{"PATCH", "/v1/blueprints/_user/entities/a%2Fb@serviceaccounts.getport.io", ""},
		{"DELETE", "/v1/blueprints/_user/entities/a%2Fb@serviceaccounts.getport.io", "delete_dependents=false"},
	}
	for i, w := range want {
		if seen[i].Method != w.method || seen[i].Path != w.path || seen[i].Query != w.query {
			t.Errorf("request %d = %s %s ?%s, want %s %s ?%s", i, seen[i].Method, seen[i].Path, seen[i].Query, w.method, w.path, w.query)
		}
		if seen[i].Method == "PUT" {
			t.Errorf("request %d uses PUT", i)
		}
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(seen[0].Body), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 3 || sent["identifier"] != saTestIdentifier || sent["title"] != "bot" {
		t.Errorf("create body keys = %v", sent)
	}
	props, _ := sent["properties"].(map[string]any)
	if len(props) != 3 || props["port_type"] != "Service Account" || props["status"] != "Active" || props["port_role"] != "Member" {
		t.Errorf("create properties = %v", props)
	}
	if seen[3].Body != `{"properties":{"status":"Disabled"}}` {
		t.Errorf("disable body = %s", seen[3].Body)
	}
}

func TestServiceAccountClient_Retry429(t *testing.T) {
	methods := []string{http.MethodPost, http.MethodGet, http.MethodPatch, http.MethodDelete}
	for _, withHeader := range []bool{true, false} {
		for _, method := range methods {
			t.Run(fmt.Sprintf("%s_header=%v", method, withHeader), func(t *testing.T) {
				calls := 0
				c, rec := newSATestClient(t, func(w http.ResponseWriter, r *http.Request) {
					calls++
					if calls == 1 {
						if withHeader {
							w.Header().Set("Retry-After", "0")
						}
						saWriteJSON(w, http.StatusTooManyRequests, `{"ok":false,"error":"rate_limited","message":"slow down"}`)
						return
					}
					saWriteJSON(w, http.StatusOK, `{"ok":true,"entity":`+saEntityJSON(saTestIdentifier)+`}`)
				})
				ctx := context.Background()
				var err error
				switch method {
				case http.MethodPost:
					_, err = c.CreateServiceAccount(ctx, map[string]any{"identifier": saTestIdentifier})
				case http.MethodGet:
					_, err = c.GetServiceAccount(ctx, saTestIdentifier)
				case http.MethodPatch:
					_, err = c.PatchServiceAccount(ctx, saTestIdentifier, map[string]any{"title": "x"})
				default:
					err = c.DeleteServiceAccount(ctx, saTestIdentifier)
				}
				if err != nil {
					t.Fatal(err)
				}
				if len(rec.all()) != 2 {
					t.Errorf("want 2 requests, got %d", len(rec.all()))
				}
			})
		}
	}

	t.Run("forever", func(t *testing.T) {
		c, rec := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "0")
			saWriteJSON(w, http.StatusTooManyRequests, `{"ok":false,"error":"rate_limited","message":"slow down"}`)
		})
		_, err := c.GetServiceAccount(context.Background(), saTestIdentifier)
		var apiErr *ServiceAccountError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
			t.Fatalf("want a 429 error, got %v", err)
		}
		if len(rec.all()) != serviceAccountMaxAttempts {
			t.Errorf("want %d requests, got %d", serviceAccountMaxAttempts, len(rec.all()))
		}
	})

	t.Run("cancelled context stops the wait", func(t *testing.T) {
		c, rec := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "30")
			saWriteJSON(w, http.StatusTooManyRequests, `{"ok":false}`)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := c.GetServiceAccount(ctx, saTestIdentifier)
		if err == nil || time.Since(start) > 5*time.Second {
			t.Fatalf("want a prompt error, got %v after %s", err, time.Since(start))
		}
		if len(rec.all()) != 1 {
			t.Errorf("want 1 request, got %d", len(rec.all()))
		}
	})

	t.Run("POST 500 is sent once", func(t *testing.T) {
		c, rec := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			saWriteJSON(w, http.StatusInternalServerError, `{"ok":false,"error":"boom","message":"down"}`)
		})
		if _, err := c.CreateServiceAccount(context.Background(), map[string]any{"identifier": saTestIdentifier}); err == nil {
			t.Fatal("want an error")
		}
		if len(rec.all()) != 1 {
			t.Errorf("want exactly 1 request, got %d", len(rec.all()))
		}
	})
}

func TestServiceAccountClient_Errors(t *testing.T) {
	status := http.StatusNotFound
	payload := `{"ok":false,"error":"not_found","message":"no such entity"}`
	c, _ := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Trace-Id", "t-1")
		saWriteJSON(w, status, payload)
	})
	ctx := context.Background()

	if _, err := c.GetServiceAccount(ctx, saTestIdentifier); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: want ErrNotFound, got %v", err)
	}
	status = http.StatusConflict
	if _, err := c.CreateServiceAccount(ctx, map[string]any{"identifier": saTestIdentifier}); !errors.Is(err, ErrConflict) {
		t.Errorf("409: want ErrConflict, got %v", err)
	}
	status = http.StatusUnprocessableEntity
	payload = `{"ok":false,"error":"invalid_request","message":"title is too short"}`
	_, err := c.CreateServiceAccount(ctx, map[string]any{"identifier": saTestIdentifier})
	var apiErr *ServiceAccountError
	if !errors.As(err, &apiErr) {
		t.Fatalf("422: want ServiceAccountError, got %v", err)
	}
	if apiErr.Status != 422 || apiErr.Code != "invalid_request" || apiErr.Message != "title is too short" || apiErr.TraceID != "t-1" {
		t.Errorf("422: got %+v", apiErr)
	}
	if !strings.Contains(err.Error(), "t-1") {
		t.Errorf("the error text must carry the trace id: %s", err)
	}

	status = http.StatusBadGateway
	payload = "<html>raw proxy body with sentinel-raw-body</html>"
	_, err = c.GetServiceAccount(ctx, saTestIdentifier)
	if err == nil || strings.Contains(err.Error(), "sentinel-raw-body") || !errors.As(err, &apiErr) || apiErr.Status != 502 {
		t.Errorf("502: want a typed error without the body, got %v", err)
	}
}

// TestServiceAccountClient_CreateDiscardsCredentials (V-U4): the plain create decodes the entity and the client
// ID (not a secret), and never the client secret.
func TestServiceAccountClient_CreateDiscardsCredentials(t *testing.T) {
	c, _ := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		saWriteJSON(w, http.StatusCreated, saCreateBody(saTestIdentifier))
	})
	entity, clientID, err := c.CreateServiceAccountWithClientID(context.Background(), map[string]any{"identifier": saTestIdentifier})
	if err != nil {
		t.Fatal(err)
	}
	if clientID != saSentinelClientID {
		t.Errorf("client ID = %q, want %q", clientID, saSentinelClientID)
	}
	encoded, _ := json.Marshal(entity)
	saNoSecrets(t, "plain create (%#v)", fmt.Sprintf("%#v", entity))
	saNoSecrets(t, "plain create (json)", string(encoded))
	saNoSentinels(t, "plain create entity (%#v)", fmt.Sprintf("%#v", entity))
	if entity.Properties.PortType != "Service Account" || entity.Identifier != saTestIdentifier {
		t.Errorf("entity = %+v", entity)
	}
	if !reflect.DeepEqual(entity.Properties.ModeratedBlueprints, []string{"a"}) {
		t.Errorf("moderated blueprints = %v", entity.Properties.ModeratedBlueprints)
	}

	// The compatibility create returns the same entity and no credential.
	plain, err := c.CreateServiceAccount(context.Background(), map[string]any{"identifier": saTestIdentifier})
	if err != nil || plain.Identifier != saTestIdentifier {
		t.Errorf("CreateServiceAccount = %+v, %v", plain, err)
	}

	// No credentials in the response: the client ID is empty and it is not an error (SoW §6).
	none, _ := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		saWriteJSON(w, http.StatusCreated, `{"ok":true,"entity":`+saEntityJSON(saTestIdentifier)+`}`)
	})
	if _, id, err := none.CreateServiceAccountWithClientID(context.Background(), map[string]any{"identifier": saTestIdentifier}); err != nil || id != "" {
		t.Errorf("without credentials: client ID %q, error %v", id, err)
	}

	// An undecodable entity: the error text holds neither credential.
	bad, _ := newSATestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		saWriteJSON(w, http.StatusCreated, `{"ok":true,"entity":"oops","additionalData":{"credentials":{"clientId":"`+saSentinelClientID+`","clientSecret":"`+saSentinelClientSecret+`"}}}`)
	})
	_, _, err = bad.CreateServiceAccountWithClientID(context.Background(), map[string]any{"identifier": saTestIdentifier})
	if err == nil {
		t.Fatal("want a decode error")
	}
	saNoSentinels(t, "decode error", err.Error())
}
