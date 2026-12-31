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

// fastAggregationPropertiesWaits makes one "second" of the retry logic a millisecond.
func fastAggregationPropertiesWaits(t *testing.T) {
	t.Helper()
	previous := aggregationPropertiesSecond
	aggregationPropertiesSecond = time.Millisecond
	t.Cleanup(func() { aggregationPropertiesSecond = previous })
}

const aggregationPropertiesTestBody = `{"ok":true,"blueprint":{"identifier":"svc","aggregationProperties":{
  "total":{"title":"Total","type":"number","target":"child","calculationSpec":{"func":"count","calculationBy":"entities"}},
  "gone":null}}}`

func aggregationPropertiesTestClient(url string) *Client {
	return NewClient(url, "", "", "test-token")
}

func TestAggregationPropertiesClient_GetDecodes(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/blueprints/a%2Fb" && r.URL.EscapedPath() != "/v1/blueprints/a%2Fb" {
			t.Errorf("request = %s %s", r.Method, r.URL.EscapedPath())
		}
		_, _ = io.WriteString(w, aggregationPropertiesTestBody)
	}))
	defer api.Close()
	got, err := aggregationPropertiesTestClient(api.URL).GetAggregationProperties(context.Background(), "a/b")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["total"].Title != "Total" || got["total"].CalculationSpec.Func != "count" {
		t.Fatalf("decoded = %+v, want the one non-null key", got)
	}
}

func TestAggregationPropertiesClient_PatchBody(t *testing.T) {
	var body map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("method = %s", r.Method)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer api.Close()
	stored, err := aggregationPropertiesTestClient(api.URL).PatchAggregationProperties(context.Background(), "svc", map[string]*AggregationProperty{
		"set": {Title: "T", Target: "child", CalculationSpec: AggregationCalculationSpec{Func: "count", CalculationBy: "entities"}, Query: json.RawMessage(`{"combinator":"and","rules":[]}`)},
		"off": nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored != nil {
		t.Errorf("a response without a blueprint must return a nil map, got %v", stored)
	}
	want := map[string]any{"aggregationProperties": map[string]any{
		"set": map[string]any{"title": "T", "target": "child", "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}, "query": map[string]any{"combinator": "and", "rules": []any{}}},
		"off": nil,
	}}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %#v, want %#v", body, want)
	}
}

func TestAggregationPropertiesClient_RateLimit(t *testing.T) {
	fastAggregationPropertiesWaits(t)
	headers := map[string]http.Header{
		"Retry-After":       {"Retry-After": {"1"}},
		"x-ratelimit-reset": {"x-ratelimit-reset": {"1"}},
		"no header":         {},
	}
	for name, header := range headers {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) <= 2 {
					for k, v := range header {
						w.Header()[k] = v
					}
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"ok":false,"message":"slow down"}`)
					return
				}
				_, _ = io.WriteString(w, aggregationPropertiesTestBody)
			}))
			defer api.Close()
			for _, method := range []string{http.MethodGet, http.MethodPatch} {
				calls.Store(0)
				var err error
				if method == http.MethodGet {
					_, err = aggregationPropertiesTestClient(api.URL).GetAggregationProperties(context.Background(), "svc")
				} else {
					_, err = aggregationPropertiesTestClient(api.URL).PatchAggregationProperties(context.Background(), "svc", map[string]*AggregationProperty{"a": nil})
				}
				if err != nil {
					t.Fatalf("%s: %v", method, err)
				}
				if got := calls.Load(); got != 3 {
					t.Errorf("%s: requests = %d, want 3 (two 429, then success)", method, got)
				}
			}
		})
	}
}

func TestAggregationPropertiesClient_RateLimitGivesUp(t *testing.T) {
	fastAggregationPropertiesWaits(t)
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-Trace-Id", "trace-9")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"ok":false,"message":"slow down"}`)
	}))
	defer api.Close()
	_, err := aggregationPropertiesTestClient(api.URL).GetAggregationProperties(context.Background(), "svc")
	var apiErr *AggregationPropertiesAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("error = %v, want a 429 API error", err)
	}
	if got := calls.Load(); got != aggregationPropertiesMaxAttempts {
		t.Errorf("requests = %d, want %d (the attempt budget)", got, aggregationPropertiesMaxAttempts)
	}
	if !strings.Contains(err.Error(), "trace_id=trace-9") {
		t.Errorf("error %q lacks the trace id", err)
	}
}

func TestAggregationPropertiesClient_RateLimitHonoursContext(t *testing.T) {
	previous := aggregationPropertiesSecond
	aggregationPropertiesSecond = time.Second
	t.Cleanup(func() { aggregationPropertiesSecond = previous })
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer api.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := aggregationPropertiesTestClient(api.URL).GetAggregationProperties(ctx, "svc")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context error", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("the wait ignored the context: took %s", time.Since(start))
	}
}

func TestAggregationPropertiesClient_RetryDelay(t *testing.T) {
	previous := aggregationPropertiesSecond
	aggregationPropertiesSecond = time.Second
	t.Cleanup(func() { aggregationPropertiesSecond = previous })
	cases := map[string]struct {
		attempt int
		header  http.Header
		want    time.Duration
	}{
		"retry-after seconds": {1, http.Header{"Retry-After": {"7"}}, 7 * time.Second},
		"reset header":        {1, http.Header{"X-Ratelimit-Reset": {"4"}}, 4 * time.Second},
		"capped":              {1, http.Header{"Retry-After": {"600"}}, 30 * time.Second},
		"backoff 1":           {1, nil, time.Second},
		"backoff 3":           {3, nil, 4 * time.Second},
		"backoff 5":           {5, nil, 16 * time.Second},
		"backoff capped":      {9, nil, 30 * time.Second},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := aggregationPropertiesRetryDelay(tc.attempt, tc.header); got != tc.want {
				t.Errorf("delay = %s, want %s", got, tc.want)
			}
		})
	}
	date := time.Now().Add(10 * time.Second).UTC().Format(http.TimeFormat)
	got := aggregationPropertiesRetryDelay(1, http.Header{"Retry-After": {date}})
	if got < 5*time.Second || got > 11*time.Second {
		t.Errorf("an HTTP date in Retry-After gave %s, want about 10s", got)
	}
}

func TestAggregationPropertiesClient_ServerError(t *testing.T) {
	fastAggregationPropertiesWaits(t)

	t.Run("GET is retried", func(t *testing.T) {
		var calls atomic.Int32
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, aggregationPropertiesTestBody)
		}))
		defer api.Close()
		if _, err := aggregationPropertiesTestClient(api.URL).GetAggregationProperties(context.Background(), "svc"); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 2 {
			t.Errorf("requests = %d, want 2", calls.Load())
		}
	})

	t.Run("PATCH is never sent again", func(t *testing.T) {
		var calls atomic.Int32
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("X-Trace-Id", "trace-5")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"ok":false,"message":"boom"}`)
		}))
		defer api.Close()
		_, err := aggregationPropertiesTestClient(api.URL).PatchAggregationProperties(context.Background(), "svc", map[string]*AggregationProperty{"a": nil})
		var apiErr *AggregationPropertiesAPIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
			t.Fatalf("error = %v, want the 500", err)
		}
		if calls.Load() != 1 {
			t.Errorf("requests = %d, want exactly 1: a PATCH is not replayed after a 5xx", calls.Load())
		}
	})
}

func TestAggregationPropertiesClient_Errors(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/blueprints/missing" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"no such blueprint"}`)
			return
		}
		w.Header().Set("X-Trace-Id", "trace-7")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"ok":false,"error":"invalid_request"}`)
	}))
	defer api.Close()
	client := aggregationPropertiesTestClient(api.URL)

	_, err := client.GetAggregationProperties(context.Background(), "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("a 404 must match ErrNotFound, got %v", err)
	}
	_, err = client.GetAggregationProperties(context.Background(), "other")
	if err == nil || !strings.Contains(err.Error(), "invalid_request") || !strings.Contains(err.Error(), "trace_id=trace-7") {
		t.Errorf("error = %v, want the error code and the trace id when there is no message", err)
	}
}
