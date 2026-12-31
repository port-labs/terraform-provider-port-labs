// SPDX-License-Identifier: MPL-2.0

package portclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type scorecardTestRequest struct {
	method string
	uri    string
	body   string
}

type scorecardTestServer struct {
	mu       sync.Mutex
	requests []scorecardTestRequest
	respond  func(call int, r *http.Request, w http.ResponseWriter)
	server   *httptest.Server
}

func (s *scorecardTestServer) calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, request := range s.requests {
		if request.method == method {
			count++
		}
	}
	return count
}

func newScorecardTestServer(t *testing.T, respond func(call int, r *http.Request, w http.ResponseWriter)) (*Client, *scorecardTestServer) {
	t.Helper()
	previous := scorecardBackoffBase
	scorecardBackoffBase = time.Millisecond
	t.Cleanup(func() { scorecardBackoffBase = previous })
	ts := &scorecardTestServer{respond: respond}
	ts.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts.mu.Lock()
		ts.requests = append(ts.requests, scorecardTestRequest{r.Method, r.RequestURI, string(body)})
		call := len(ts.requests)
		ts.mu.Unlock()
		ts.respond(call, r, w)
	}))
	t.Cleanup(ts.server.Close)
	return NewClient(ts.server.URL, "", "", "static-token"), ts
}

const scorecardTestOK = `{"ok":true,"scorecard":{"identifier":"quality","title":"Quality","rules":[{"identifier":"r1","title":"R1","level":"Gold","query":{"combinator":"and","conditions":[{"property":"x","operator":"isEmpty"}]},"properties":{}}],"createdAt":"2026-01-02T03:04:05.000Z","createdBy":"me"}}`

func writeScorecardJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestScorecardClientRetriesTooManyRequestsOnEveryMethod(t *testing.T) {
	headers := map[string]http.Header{
		"retry-after":         {"Retry-After": {"0"}},
		"x-ratelimit-reset":   {"X-Ratelimit-Reset": {"0"}},
		"without any headers": {},
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		for name, header := range headers {
			t.Run(method+" with "+name, func(t *testing.T) {
				client, server := newScorecardTestServer(t, func(call int, _ *http.Request, w http.ResponseWriter) {
					if call == 1 {
						for key, values := range header {
							w.Header()[key] = values
						}
						writeScorecardJSON(w, http.StatusTooManyRequests, `{"ok":false,"error":"rate_limited","message":"slow down"}`)
						return
					}
					writeScorecardJSON(w, http.StatusOK, `{"ok":true}`)
				})
				if _, err := client.scorecardRequest(context.Background(), method, "/v1/blueprints/bp/scorecards", []byte("{}")); err != nil {
					t.Fatalf("a 429 must be retried: %v", err)
				}
				if got := server.calls(method); got != 2 {
					t.Fatalf("expected 2 attempts, got %d", got)
				}
			})
		}
	}
}

func TestScorecardClientRetryDelayIsBounded(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := scorecardRetryDelay(http.Header{"Retry-After": {"2"}}, 1, now); got != 2*time.Second {
		t.Fatalf("Retry-After seconds: %v", got)
	}
	date := now.Add(3 * time.Second).UTC().Format(http.TimeFormat)
	if got := scorecardRetryDelay(http.Header{"Retry-After": {date}}, 1, now); got != 3*time.Second {
		t.Fatalf("Retry-After date: %v", got)
	}
	if got := scorecardRetryDelay(http.Header{"X-Ratelimit-Reset": {"4"}}, 1, now); got != 4*time.Second {
		t.Fatalf("x-ratelimit-reset: %v", got)
	}
	if first, third := scorecardRetryDelay(nil, 1, now), scorecardRetryDelay(nil, 3, now); third != 4*first {
		t.Fatalf("exponential backoff: %v then %v", first, third)
	}
	client, server := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		w.Header().Set("Retry-After", "3600")
		writeScorecardJSON(w, http.StatusTooManyRequests, `{"ok":false,"error":"rate_limited","message":"later"}`)
	})
	started := time.Now()
	_, err := client.scorecardRequest(context.Background(), http.MethodGet, "/v1/blueprints/bp/scorecards/x", nil)
	var apiErr *ScorecardAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("a delay beyond the request deadline must return the 429, got %v", err)
	}
	if time.Since(started) > 5*time.Second || server.calls(http.MethodGet) != 1 {
		t.Fatalf("must not wait past the deadline: waited %v over %d calls", time.Since(started), server.calls(http.MethodGet))
	}
}

func TestScorecardClientCreateAfterServerErrorSendsOnePostAndOneGet(t *testing.T) {
	body := ScorecardWrite{Identifier: "quality", Title: "Quality", Rules: []byte(`[{"identifier":"r1","title":"R1","level":"Gold","query":{"combinator":"and","conditions":[{"property":"x","operator":"isEmpty"}]},"properties":{},"relations":{}}]`), Properties: []byte("{}"), Relations: []byte("{}")}
	cases := []struct {
		name   string
		get    func(w http.ResponseWriter)
		assert func(t *testing.T, card *Scorecard, err error)
	}{
		{"not found returns the original error", func(w http.ResponseWriter) {
			writeScorecardJSON(w, http.StatusNotFound, `{"ok":false,"error":"not_found","message":"missing"}`)
		}, func(t *testing.T, card *Scorecard, err error) {
			var apiErr *ScorecardAPIError
			if card != nil || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
				t.Fatalf("want the original 500, got %v, %v", card, err)
			}
		}},
		{"a matching scorecard is adopted", func(w http.ResponseWriter) {
			writeScorecardJSON(w, http.StatusOK, scorecardTestOK)
		}, func(t *testing.T, card *Scorecard, err error) {
			if err != nil || card == nil || card.Identifier != "quality" {
				t.Fatalf("a scorecard equal to the request must be adopted: %v, %v", card, err)
			}
		}},
		{"a different scorecard is an ambiguous create", func(w http.ResponseWriter) {
			writeScorecardJSON(w, http.StatusOK, strings.Replace(scorecardTestOK, "Quality", "Somebody else's", 1))
		}, func(t *testing.T, card *Scorecard, err error) {
			var ambiguous *ScorecardAmbiguousCreateError
			if card != nil || !errors.As(err, &ambiguous) {
				t.Fatalf("a different scorecard must not be adopted: %v, %v", card, err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, server := newScorecardTestServer(t, func(_ int, r *http.Request, w http.ResponseWriter) {
				if r.Method == http.MethodPost {
					writeScorecardJSON(w, http.StatusInternalServerError, `{"ok":false,"error":"boom","message":"boom"}`)
					return
				}
				tc.get(w)
			})
			card, err := client.CreateScorecard(context.Background(), "bp", body)
			tc.assert(t, card, err)
			if server.calls(http.MethodPost) != 1 || server.calls(http.MethodGet) != 1 {
				t.Fatalf("want exactly one POST and one GET, got %d and %d", server.calls(http.MethodPost), server.calls(http.MethodGet))
			}
		})
	}
}

func TestScorecardClientCreateClientErrorDoesNotRead(t *testing.T) {
	client, server := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		w.Header().Set("X-Trace-Id", "trace-1")
		writeScorecardJSON(w, http.StatusUnprocessableEntity, `{"ok":false,"error":"invalid_request","message":"level is unknown","details":{"path":["rules",0,"level"]}}`)
	})
	_, err := client.CreateScorecard(context.Background(), "bp", ScorecardWrite{Identifier: "quality", Title: "Quality", Rules: []byte("[]")})
	var apiErr *ScorecardAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 422 || len(apiErr.DetailsPath) != 3 || apiErr.DetailsPath[0] != "rules" {
		t.Fatalf("want the 422 with its details path, got %v", err)
	}
	if !strings.Contains(err.Error(), "trace_id=trace-1") || !strings.Contains(err.Error(), "level is unknown") {
		t.Fatalf("the error must carry Port's message and trace id: %v", err)
	}
	if server.calls(http.MethodGet) != 0 || server.calls(http.MethodPost) != 1 {
		t.Fatalf("a 422 sends one POST and no GET")
	}
}

func TestScorecardClientRetriesServerErrorsOnlyForRepeatableMethods(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			client, server := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
				writeScorecardJSON(w, http.StatusBadGateway, `{"ok":false,"error":"bad_gateway","message":"upstream"}`)
			})
			if _, err := client.scorecardRequest(context.Background(), method, "/v1/blueprints/bp/scorecards/x", nil); err == nil {
				t.Fatal("a persistent 502 must fail")
			}
			if got := server.calls(method); got != scorecardMaxAttempts {
				t.Fatalf("%s must be attempted %d times, got %d", method, scorecardMaxAttempts, got)
			}
		})
	}
	client, server := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		writeScorecardJSON(w, http.StatusBadGateway, `{"ok":false,"error":"bad_gateway","message":"upstream"}`)
	})
	_, _ = client.scorecardRequest(context.Background(), http.MethodPost, "/v1/blueprints/bp/scorecards", []byte("{}"))
	if got := server.calls(http.MethodPost); got != 1 {
		t.Fatalf("a POST must never be replayed after a 5xx, got %d attempts", got)
	}
}

func TestScorecardClientEscapesPathSegmentsAndMapsErrors(t *testing.T) {
	var uri string
	client, _ := newScorecardTestServer(t, func(_ int, r *http.Request, w http.ResponseWriter) {
		uri = r.RequestURI
		if r.Method == http.MethodDelete {
			w.Header().Set("X-Trace-Id", "t-404")
			writeScorecardJSON(w, http.StatusNotFound, `{"ok":false,"error":"not_found","message":"gone"}`)
			return
		}
		writeScorecardJSON(w, http.StatusOK, scorecardTestOK)
	})
	if _, err := client.GetScorecard(context.Background(), "a/b:c", "q\\x'y=z"); err != nil {
		t.Fatal(err)
	}
	if want := "/v1/blueprints/a%2Fb:c/scorecards/q%5Cx%27y=z"; uri != want {
		t.Fatalf("request URI %q, want %q", uri, want)
	}
	if err := client.DeleteScorecard(context.Background(), "bp", "gone"); err != nil {
		t.Fatalf("deleting an absent scorecard is success: %v", err)
	}

	conflict, _ := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		w.Header().Set("X-Trace-Id", "t-409")
		writeScorecardJSON(w, http.StatusConflict, `{"ok":false,"error":"conflict","message":"exists"}`)
	})
	_, err := conflict.CreateScorecard(context.Background(), "bp", ScorecardWrite{Identifier: "q", Title: "Q", Rules: []byte("[]")})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "trace_id=t-409") {
		t.Fatalf("a 409 must satisfy ErrConflict and carry the trace id: %v", err)
	}
	if _, err := client.GetScorecard(context.Background(), "bp", "x"); err != nil {
		t.Fatal(err)
	}
	missing, _ := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		writeScorecardJSON(w, http.StatusNotFound, `{"ok":false,"error":"not_found","message":"no"}`)
	})
	if _, err := missing.GetScorecard(context.Background(), "bp", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a 404 must satisfy ErrNotFound: %v", err)
	}
}

func TestScorecardClientDecodesEnvelopes(t *testing.T) {
	good := map[string]string{
		"get":               scorecardTestOK,
		"numbers and nulls": `{"ok":true,"scorecard":{"identifier":"q","title":"T","filter":null,"createdAt":5}}`,
	}
	for name, raw := range good {
		if card, err := scorecardDecodeEnvelope([]byte(raw)); err != nil || card.Identifier == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string]string{
		"ok false":           `{"ok":false,"scorecard":{"identifier":"q"}}`,
		"not json":           "<html>",
		"missing scorecard":  `{"ok":true}`,
		"missing identifier": `{"ok":true,"scorecard":{"title":"T"}}`,
		"missing ok":         `{"scorecard":{"identifier":"q"}}`,
	}
	for name, raw := range bad {
		if _, err := scorecardDecodeEnvelope([]byte(raw)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	for _, ok := range []string{"", "  ", `{"ok":true}`, `{"scorecard":{}}`} {
		if err := scorecardCheckWriteResponse([]byte(ok)); err != nil {
			t.Errorf("write response %q: %v", ok, err)
		}
	}
	for _, failure := range []string{"<html>", `{"ok":false}`} {
		if err := scorecardCheckWriteResponse([]byte(failure)); err == nil {
			t.Errorf("write response %q must be an error", failure)
		}
	}
}

func TestScorecardClientListEnvelope(t *testing.T) {
	client, _ := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		writeScorecardJSON(w, http.StatusOK, `{"ok":true,"scorecards":[{"identifier":"a","title":"A"},{"title":"no identifier"}]}`)
	})
	cards, err := client.ListScorecards(context.Background(), "bp")
	if err != nil || len(cards) != 2 || cards[0].Identifier != "a" || cards[1].Identifier != "" {
		t.Fatalf("list: %v, %v", cards, err)
	}
	other, _ := newScorecardTestServer(t, func(_ int, _ *http.Request, w http.ResponseWriter) {
		writeScorecardJSON(w, http.StatusOK, `{"ok":true,"entities":[]}`)
	})
	if _, err := other.ListScorecards(context.Background(), "bp"); err == nil {
		t.Fatal("an unrecognized envelope must be an error")
	}
}

func TestScorecardCoversIgnoresServerAdditionsAndEmptyValues(t *testing.T) {
	card, err := scorecardDecodeEnvelope([]byte(scorecardTestOK))
	if err != nil {
		t.Fatal(err)
	}
	same := `{"identifier":"quality","title":"Quality","rules":[{"identifier":"r1","title":"R1","level":"Gold","query":{"combinator":"and","conditions":[{"operator":"isEmpty","property":"x"}]},"relations":{}}],"properties":{},"relations":{}}`
	if !scorecardCovers([]byte(same), card) {
		t.Fatal("equal request must be covered")
	}
	different := strings.Replace(same, `"level":"Gold"`, `"level":"Silver"`, 1)
	if scorecardCovers([]byte(different), card) {
		t.Fatal("a different rule level must not be covered")
	}
}
