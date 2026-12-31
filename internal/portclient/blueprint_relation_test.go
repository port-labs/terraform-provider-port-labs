// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const blueprintRelationTestBlueprint = `{"ok":true,"blueprint":{"identifier":"svc","relations":{` +
	`"owner":{"target":"team","many":false,"required":true,"title":"Owner","type":"x","union":false},` +
	`"bare":{"target":"team","many":true,"required":false}}}}`

func blueprintRelationTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "test-token")
}

func blueprintRelationFastRetries(t *testing.T) {
	t.Helper()
	oldBase, oldMax := blueprintRelationRetryBase, blueprintRelationRetryMax
	blueprintRelationRetryBase, blueprintRelationRetryMax = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { blueprintRelationRetryBase, blueprintRelationRetryMax = oldBase, oldMax })
}

func TestBlueprintRelationGetDecodesRelation(t *testing.T) {
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/v1/blueprints/team:a%2Fb" {
			t.Errorf("path = %s, want the escaped blueprint identifier", r.URL.EscapedPath())
		}
		_, _ = io.WriteString(w, blueprintRelationTestBlueprint)
	})

	relation, err := c.GetBlueprintRelation(t.Context(), "team:a/b", "owner")
	if err != nil {
		t.Fatalf("GetBlueprintRelation: %v", err)
	}
	if relation.Target != "team" || !relation.Required || relation.Many || relation.Title == nil || *relation.Title != "Owner" {
		t.Fatalf("relation = %+v", relation)
	}
	bare, err := c.GetBlueprintRelation(t.Context(), "team:a/b", "bare")
	if err != nil {
		t.Fatalf("GetBlueprintRelation bare: %v", err)
	}
	if bare.Title != nil || bare.Description != nil || !bare.Many {
		t.Fatalf("bare relation = %+v, want absent title and description", bare)
	}
}

func TestBlueprintRelationGetDistinguishesMissingBlueprintAndKey(t *testing.T) {
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/gone") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"no blueprint"}`)
			return
		}
		_, _ = io.WriteString(w, blueprintRelationTestBlueprint)
	})

	_, err := c.GetBlueprintRelation(t.Context(), "gone", "owner")
	var missing *BlueprintRelationNotFoundError
	if !errors.As(err, &missing) || !missing.BlueprintMissing || !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing blueprint error = %v", err)
	}
	_, err = c.GetBlueprintRelation(t.Context(), "svc", "other")
	if !errors.As(err, &missing) || missing.BlueprintMissing || !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing key error = %v", err)
	}
}

func TestBlueprintRelationSetSendsOnlyTheOwnedKey(t *testing.T) {
	var method string
	var body map[string]any
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = io.WriteString(w, blueprintRelationTestBlueprint)
	})

	title := "Owner"
	relation, err := c.SetBlueprintRelation(t.Context(), "svc", "owner", BlueprintRelationInput{Target: "team", Required: true, Title: &title})
	if err != nil {
		t.Fatalf("SetBlueprintRelation: %v", err)
	}
	if relation.Target != "team" {
		t.Fatalf("relation = %+v", relation)
	}
	if method != http.MethodPatch {
		t.Fatalf("method = %s, want PATCH", method)
	}
	relations, _ := body["relations"].(map[string]any)
	if len(body) != 1 || len(relations) != 1 {
		t.Fatalf("body = %v, want one relations key", body)
	}
	owner, _ := relations["owner"].(map[string]any)
	if owner["target"] != "team" || owner["many"] != false || owner["required"] != true || owner["title"] != "Owner" {
		t.Fatalf("owner = %v", owner)
	}
	if _, ok := owner["description"]; ok {
		t.Fatalf("owner = %v, want description omitted when unset", owner)
	}
}

func TestBlueprintRelationSetReadsBackWhenResponseLacksKey(t *testing.T) {
	var calls atomic.Int32
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == http.MethodPatch {
			_, _ = io.WriteString(w, `{"ok":true,"blueprint":{"identifier":"svc","relations":{}}}`)
			return
		}
		_, _ = io.WriteString(w, blueprintRelationTestBlueprint)
	})

	relation, err := c.SetBlueprintRelation(t.Context(), "svc", "owner", BlueprintRelationInput{Target: "team"})
	if err != nil || relation.Target != "team" {
		t.Fatalf("SetBlueprintRelation = %+v, %v", relation, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want PATCH then one GET", calls.Load())
	}
}

func TestBlueprintRelationRemoveSendsNull(t *testing.T) {
	var raw []byte
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"ok":true,"blueprint":{"identifier":"svc","relations":{}}}`)
	})

	if err := c.RemoveBlueprintRelation(t.Context(), "svc", "owner"); err != nil {
		t.Fatalf("RemoveBlueprintRelation: %v", err)
	}
	if string(raw) != `{"relations":{"owner":null}}` {
		t.Fatalf("body = %s, want only the owned key set to null", raw)
	}
}

func TestBlueprintRelationRemoveToleratesMissingObjects(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"blueprint gone": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"gone"}`)
		},
		"key gone": func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = io.WriteString(w, `{"ok":false,"error":"invalid","message":"relation does not exist"}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"blueprint":{"identifier":"svc","relations":{}}}`)
		},
	}
	for name, handler := range cases {
		t.Run(name, func(t *testing.T) {
			if err := blueprintRelationTestClient(t, handler).RemoveBlueprintRelation(t.Context(), "svc", "owner"); err != nil {
				t.Fatalf("RemoveBlueprintRelation: %v, want success", err)
			}
		})
	}

	failing := blueprintRelationTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"ok":false,"error":"invalid","message":"cannot remove"}`)
			return
		}
		_, _ = io.WriteString(w, blueprintRelationTestBlueprint)
	})
	if err := failing.RemoveBlueprintRelation(t.Context(), "svc", "owner"); err == nil {
		t.Fatal("RemoveBlueprintRelation succeeded although the key is still present")
	}
}

func TestBlueprintRelationRetriesRateLimitWithAndWithoutHeaders(t *testing.T) {
	blueprintRelationFastRetries(t)
	for name, headers := range map[string]map[string]string{
		"no headers":    nil,
		"retry-after":   {"Retry-After": "0"},
		"ratelimit-key": {"x-ratelimit-reset": "0"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			c := blueprintRelationTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					for k, v := range headers {
						w.Header().Set(k, v)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = io.WriteString(w, blueprintRelationTestBlueprint)
			})
			if _, err := c.SetBlueprintRelation(t.Context(), "svc", "owner", BlueprintRelationInput{Target: "team"}); err != nil {
				t.Fatalf("SetBlueprintRelation after a 429: %v", err)
			}
			if calls.Load() != 2 {
				t.Fatalf("calls = %d, want the 429 replayed once", calls.Load())
			}
		})
	}
}

func TestBlueprintRelationWriteIsNotRepeatedAfterServerError(t *testing.T) {
	blueprintRelationFastRetries(t)
	var calls atomic.Int32
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"ok":false,"error":"bad_gateway","message":"upstream"}`)
	})
	_, err := c.SetBlueprintRelation(t.Context(), "svc", "owner", BlueprintRelationInput{Target: "team"})
	var apiErr *BlueprintRelationAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("error = %v, want the 502", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want a single write", calls.Load())
	}
}

func TestBlueprintRelationErrorCarriesTraceID(t *testing.T) {
	c := blueprintRelationTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-1")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"ok":false,"error":"invalid","message":"target does not exist"}`)
	})
	_, err := c.SetBlueprintRelation(t.Context(), "svc", "owner", BlueprintRelationInput{Target: "nope"})
	if err == nil || !strings.Contains(err.Error(), "target does not exist") || !strings.Contains(err.Error(), "trace-1") {
		t.Fatalf("error = %v, want message and trace id", err)
	}
}
