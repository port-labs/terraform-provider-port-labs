// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// withEntitySettle turns the wait for Port to settle on for one test, with a short interval.
func withEntitySettle(t *testing.T) {
	t.Helper()
	timeout, interval := entitySettleTimeout, entitySettleInterval
	entitySettleTimeout, entitySettleInterval = 5*time.Second, time.Millisecond
	t.Cleanup(func() { entitySettleTimeout, entitySettleInterval = timeout, interval })
}

// TestEntitySettle_CreateWaitsForTeam: Port answers a create, but a read still lacks the team for a moment. The
// create reads again until the team shows, and keeps the planned state either way.
func TestEntitySettle_CreateWaitsForTeam(t *testing.T) {
	withEntitySettle(t)
	const without = `{"identifier":"item","title":"T","team":[],"properties":{},"relations":{}}`
	const with = `{"identifier":"item","title":"T","team":["a"],"properties":{},"relations":{}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(without)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(without)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(without)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(with)})
	p := newEntityProto(t, url)
	created := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T", "teams": []string{"a"}}))
	if got := p.attrs(created.val)["teams"]; got != "[a]" {
		t.Errorf("teams after create = %s, want [a]", got)
	}
}

// TestEntitySettle_CreateGivesUpQuietly: a read that never shows the team ends the wait without an error, and the
// state holds the plan, so the next refresh and plan show the real difference.
func TestEntitySettle_CreateGivesUpQuietly(t *testing.T) {
	timeout, interval := entitySettleTimeout, entitySettleInterval
	entitySettleTimeout, entitySettleInterval = 3*time.Millisecond, time.Millisecond
	t.Cleanup(func() { entitySettleTimeout, entitySettleInterval = timeout, interval })
	const without = `{"identifier":"item","title":"T","team":[],"properties":{},"relations":{}}`
	// The number of reads before the wait ends depends on the clock, so every request gets the same answer.
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = io.WriteString(w, entityResp(without))
	}))
	t.Cleanup(server.Close)
	p := newEntityProto(t, server.URL)
	created := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item", "title": "T", "teams": []string{"a"}}))
	if got := p.attrs(created.val)["teams"]; got != "[a]" {
		t.Errorf("teams after create = %s, want the planned [a]", got)
	}
	if got := requests.Load(); got < 2 {
		t.Errorf("the create made %d request(s), want a read after the write", got)
	}
}

// TestEntitySettle_DeleteWaitsUntilGone: a delete reads the entity until Port answers not found.
func TestEntitySettle_DeleteWaitsUntilGone(t *testing.T) {
	withEntitySettle(t)
	const entity = `{"identifier":"item","properties":{},"relations":{}}`
	url, _ := newEntityServer(t,
		entityExchange{method: "POST", path: entityTestCollection, status: 201, body: entityResp(entity)},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(entity)},
		entityExchange{method: "DELETE", path: entityTestItem, body: `{"ok":true}`},
		entityExchange{method: "GET", path: entityTestItem, body: entityResp(entity)},
		entityExchange{method: "GET", path: entityTestItem, status: 404, body: `{"ok":false}`})
	p := newEntityProto(t, url)
	created := p.apply(nil, p.cfg(map[string]any{"blueprint": "bp", "identifier": "item"}))
	if diags := p.destroy(created); entityHasError(diags) {
		t.Fatalf("destroy: %s", entityDiagText(diags))
	}
}
