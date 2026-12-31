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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// searchTestRules has a plain rule, a nested group and a null value.
const searchTestRules = `[{"property":"$blueprint","operator":"=","value":"service"},{"combinator":"or","rules":[{"property":"name","operator":"=","value":null},{"property":"tier","operator":"in","value":["a","b"]}]}]`

func searchTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "", "static-token")
}

func searchTestRequest() SearchEntitiesRequest {
	return SearchEntitiesRequest{Combinator: "and", Rules: json.RawMessage(searchTestRules)}
}

// searchRecordSleeps replaces the sleep and the clock for one test.
func searchRecordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	oldSleep, oldNow := searchSleep, searchNow
	searchSleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	searchNow = func() time.Time { return time.Unix(2_000_000_000, 0) }
	t.Cleanup(func() { searchSleep, searchNow = oldSleep, oldNow })
	return &waits
}

const searchTestOKBody = `{"ok":true,"entities":[{"identifier":"a","blueprint":"service","properties":{"name":"A"}}],"matchingBlueprints":["service"],"failedBlueprints":[]}`

func TestSearchClient_Request(t *testing.T) {
	var calls int32
	client := searchTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/entities/search" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer static-token" {
			t.Errorf("Authorization = %q", got)
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("body is not a JSON object: %v", err)
		}
		if len(body) != 2 || body["combinator"] == nil || body["rules"] == nil {
			t.Errorf("body keys = %v, want exactly combinator and rules", body)
		}
		var sent, want any
		_ = json.Unmarshal(body["rules"], &sent)
		_ = json.Unmarshal([]byte(searchTestRules), &want)
		if !reflect.DeepEqual(sent, want) {
			t.Errorf("rules = %s, want %s", body["rules"], searchTestRules)
		}
		if string(body["combinator"]) != `"and"` {
			t.Errorf("combinator = %s", body["combinator"])
		}
		_, _ = w.Write([]byte(searchTestOKBody))
	})

	resp, err := client.SearchEntities(context.Background(), searchTestRequest())
	if err != nil {
		t.Fatalf("SearchEntities: %v", err)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
	if !resp.OK || resp.Entities == nil || len(*resp.Entities) != 1 || len(resp.MatchingBlueprints) != 1 {
		t.Fatalf("unexpected response %+v", resp)
	}
}

func TestSearchClient_QueryString(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name    string
		request SearchEntitiesRequest
		raw     string
		check   func(t *testing.T, q map[string][]string)
	}{
		{name: "nothing set", request: searchTestRequest(), raw: ""},
		{
			name:    "include and exclude repeat in order",
			request: SearchEntitiesRequest{Combinator: "and", Rules: json.RawMessage("[]"), Include: []string{"identifier", "properties.name"}, Exclude: []string{"title"}},
			raw:     "exclude=title&include=identifier&include=properties.name",
			check: func(t *testing.T, q map[string][]string) {
				if !reflect.DeepEqual(q["include"], []string{"identifier", "properties.name"}) || !reflect.DeepEqual(q["exclude"], []string{"title"}) {
					t.Errorf("query = %v", q)
				}
			},
		},
		{
			name:    "true is sent",
			request: SearchEntitiesRequest{Combinator: "or", Rules: json.RawMessage("[]"), ExcludeCalculatedProperties: &yes},
			raw:     "exclude_calculated_properties=true",
		},
		{
			name:    "explicit false is sent",
			request: SearchEntitiesRequest{Combinator: "or", Rules: json.RawMessage("[]"), AttachTitleToRelation: &no},
			raw:     "attach_title_to_relation=false",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var raw string
			client := searchTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				raw = r.URL.RawQuery
				if tt.check != nil {
					tt.check(t, r.URL.Query())
				}
				_, _ = w.Write([]byte(searchTestOKBody))
			})
			if _, err := client.SearchEntities(context.Background(), tt.request); err != nil {
				t.Fatalf("SearchEntities: %v", err)
			}
			if raw != tt.raw {
				t.Errorf("RawQuery = %q, want %q", raw, tt.raw)
			}
			if strings.Contains(raw, "%2C") || strings.Contains(raw, ",") {
				t.Errorf("query %q joins values with a comma", raw)
			}
		})
	}
}

func TestSearchClient_Retry429(t *testing.T) {
	waits := searchRecordSleeps(t)
	responses := []http.Header{
		{"Retry-After": {"1"}},
		{"X-Ratelimit-Reset": {"3"}},
		{"X-Ratelimit-Reset": {"2000000005"}},
		{},
	}
	var calls int32
	client := searchTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := int(atomic.AddInt32(&calls, 1))
		if n <= len(responses) {
			for k, v := range responses[n-1] {
				w.Header()[k] = v
			}
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error":"rate_limited","message":"slow down"}`))
			return
		}
		_, _ = w.Write([]byte(searchTestOKBody))
	})

	if _, err := client.SearchEntities(context.Background(), searchTestRequest()); err != nil {
		t.Fatalf("SearchEntities: %v", err)
	}
	want := []time.Duration{time.Second, 3 * time.Second, 5 * time.Second, 8 * time.Second}
	if !reflect.DeepEqual(*waits, want) {
		t.Errorf("waits = %v, want %v", *waits, want)
	}
	if n := atomic.LoadInt32(&calls); n != 5 {
		t.Errorf("requests = %d, want 5", n)
	}
}

func TestSearchClient_Retry429Exhausted(t *testing.T) {
	waits := searchRecordSleeps(t)
	var calls int32
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("X-Trace-Id", "trace-429")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error":"rate_limited","message":"slow down"}`))
	})

	_, err := client.SearchEntities(context.Background(), searchTestRequest())
	var apiErr *SearchAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests || apiErr.TraceID != "trace-429" {
		t.Fatalf("error = %v, want a 429 SearchAPIError with the trace id", err)
	}
	if n := atomic.LoadInt32(&calls); n != searchMaxAttempts {
		t.Errorf("requests = %d, want %d", n, searchMaxAttempts)
	}
	if len(*waits) != searchMaxAttempts-1 {
		t.Errorf("waits = %v, want %d of them", *waits, searchMaxAttempts-1)
	}
}

func TestSearchClient_RetryWaitIsCapped(t *testing.T) {
	waits := searchRecordSleeps(t)
	var calls int32
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.Header().Set("Retry-After", "86400")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(searchTestOKBody))
	})
	if _, err := client.SearchEntities(context.Background(), searchTestRequest()); err != nil {
		t.Fatalf("SearchEntities: %v", err)
	}
	if !reflect.DeepEqual(*waits, []time.Duration{searchMaxWait}) {
		t.Errorf("waits = %v, want one wait of %v", *waits, searchMaxWait)
	}
}

func TestSearchClient_Retry429StopsWhenContextEnds(t *testing.T) {
	var calls int32
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := client.SearchEntities(ctx, searchTestRequest())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context deadline", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("the wait ignored the context")
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestSearchClient_NoRetryOn5xx(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{"500 with envelope", http.StatusInternalServerError, `{"ok":false,"error":"boom","message":"server broke"}`},
		{"502", http.StatusBadGateway, `{"ok":false,"error":"bad_gateway","message":"upstream"}`},
		{"503", http.StatusServiceUnavailable, `{"ok":false,"error":"unavailable","message":"later"}`},
		{"500 with unreadable body", http.StatusInternalServerError, "<html>oops</html>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int32
			client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				atomic.AddInt32(&calls, 1)
				w.Header().Set("X-Trace-Id", "trace-5xx")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := client.SearchEntities(context.Background(), searchTestRequest())
			var apiErr *SearchAPIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %v, want *SearchAPIError", err)
			}
			if apiErr.StatusCode != tt.status || apiErr.TraceID != "trace-5xx" {
				t.Errorf("error = %+v", apiErr)
			}
			if n := atomic.LoadInt32(&calls); n != 1 {
				t.Errorf("requests = %d, want exactly 1", n)
			}
			if !strings.Contains(err.Error(), "trace-5xx") {
				t.Errorf("error text %q lacks the trace id", err.Error())
			}
		})
	}
}

func TestSearchClient_ErrorEnvelope(t *testing.T) {
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-422")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_request","message":"rules[0] is wrong"}`))
	})
	_, err := client.SearchEntities(context.Background(), searchTestRequest())
	var apiErr *SearchAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v", err)
	}
	if apiErr.Code != "invalid_request" || apiErr.Message != "rules[0] is wrong" {
		t.Errorf("error = %+v", apiErr)
	}
	for _, want := range []string{"422", "rules[0] is wrong", "trace-422"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error text %q lacks %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "static-token") {
		t.Errorf("error text leaks the token")
	}
}

func TestSearchClient_UnreadableSuccess(t *testing.T) {
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Trace-Id", "trace-200")
		_, _ = w.Write([]byte("not json"))
	})
	_, err := client.SearchEntities(context.Background(), searchTestRequest())
	var apiErr *SearchAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusOK || apiErr.TraceID != "trace-200" {
		t.Fatalf("error = %v, want a 200 SearchAPIError with the trace id", err)
	}
}

func TestSearchClient_RejectsBadRules(t *testing.T) {
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("no request expected")
	})
	for _, rules := range []string{"", "not json"} {
		if _, err := client.SearchEntities(context.Background(), SearchEntitiesRequest{Combinator: "and", Rules: json.RawMessage(rules)}); err == nil {
			t.Errorf("rules %q: expected an error", rules)
		}
	}
}

func TestSearchClient_ReauthenticatesOnceOn401(t *testing.T) {
	var authCalls, searchCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/access_token":
			n := atomic.AddInt32(&authCalls, 1)
			token := "first-token"
			if n > 1 {
				token = "second-token"
			}
			_, _ = w.Write([]byte(`{"ok":true,"accessToken":"` + token + `","expiresIn":3600}`))
		case "/v1/entities/search":
			atomic.AddInt32(&searchCalls, 1)
			if r.Header.Get("Authorization") != "Bearer second-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"ok":false,"error":"unauthorized","message":"expired"}`))
				return
			}
			_, _ = w.Write([]byte(searchTestOKBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL, "id", "secret", "")
	if _, err := client.SearchEntities(context.Background(), searchTestRequest()); err != nil {
		t.Fatalf("SearchEntities: %v", err)
	}
	if atomic.LoadInt32(&authCalls) != 2 || atomic.LoadInt32(&searchCalls) != 2 {
		t.Errorf("auth calls = %d, search calls = %d, want 2 and 2", authCalls, searchCalls)
	}
}

func TestSearchClient_StaticToken401IsNotRetried(t *testing.T) {
	var calls int32
	client := searchTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error":"unauthorized","message":"bad token"}`))
	})
	_, err := client.SearchEntities(context.Background(), searchTestRequest())
	var apiErr *SearchAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("error = %v, want a 401 SearchAPIError", err)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}
