// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The list RPCs are only on the deprecated interface until plugin-go moves them into ProviderServer.
func (h *scorecardHarness) listServer() tfprotov6.ProviderServerWithListResource { //nolint:staticcheck // SA1019: no other way to call ListResource
	h.t.Helper()
	server, ok := h.server.(tfprotov6.ProviderServerWithListResource) //nolint:staticcheck // SA1019: see above
	if !ok {
		h.t.Fatal("the provider server does not serve list resources")
	}
	return server
}

func (h *scorecardHarness) startList(include bool, limit int64) *tfprotov6.ListResourceServerStream {
	h.t.Helper()
	stream, err := h.listServer().ListResource(context.Background(), &tfprotov6.ListResourceRequest{
		TypeName: scorecardTestType, Config: h.value(`{"blueprint":"service"}`), IncludeResource: include, Limit: limit,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return stream
}

func (h *scorecardHarness) list(include bool, limit int64) []tfprotov6.ListResourceResult {
	h.t.Helper()
	var results []tfprotov6.ListResourceResult
	for result := range h.startList(include, limit).Results {
		results = append(results, result)
	}
	return results
}

func (h *scorecardHarness) seedMany(ids ...string) {
	for _, id := range ids {
		h.port.seed("service", map[string]any{
			"identifier": id, "title": "Title of " + id,
			"rules": []any{map[string]any{"identifier": "r", "title": "R", "level": "Gold", "query": map[string]any{"combinator": "and", "conditions": []any{map[string]any{"property": "x", "operator": "isEmpty"}}}}},
		})
	}
}

func (h *scorecardHarness) requestCount(method string) int {
	count := 0
	for _, request := range h.port.log() {
		if request.method == method {
			count++
		}
	}
	return count
}

func TestScorecardListResultsCarryIdentityAndDisplayName(t *testing.T) {
	h := newScorecardHarness(t)
	h.seedMany("a", "b", "c")
	results := h.list(false, 0)
	if len(results) != 3 {
		t.Fatalf("want 3 results, got %d", len(results))
	}
	for i, id := range []string{"a", "b", "c"} {
		if d := scorecardHasError(results[i].Diagnostics); d != nil {
			t.Fatalf("result %d: %s", i, d.Detail)
		}
		if results[i].DisplayName != "Title of "+id {
			t.Errorf("display name %q", results[i].DisplayName)
		}
		identity, err := results[i].Identity.IdentityData.Unmarshal(h.identity)
		if err != nil {
			t.Fatal(err)
		}
		var parts map[string]tftypes.Value
		if err := identity.As(&parts); err != nil {
			t.Fatal(err)
		}
		var blueprint, identifier string
		_ = parts["blueprint"].As(&blueprint)
		_ = parts["identifier"].As(&identifier)
		if blueprint != "service" || identifier != id {
			t.Errorf("identity = %q, %q", blueprint, identifier)
		}
	}
	if got := h.requestCount("GET"); got != 1 {
		t.Errorf("without include_resource the list reads no single scorecard: %d GETs", got)
	}
}

func TestScorecardListIncludesTheResourceWhenAsked(t *testing.T) {
	h := newScorecardHarness(t)
	h.seedMany("a", "b")
	results := h.list(true, 0)
	if len(results) != 2 {
		t.Fatalf("want 2 results, got %d", len(results))
	}
	for _, result := range results {
		if d := scorecardHasError(result.Diagnostics); d != nil {
			t.Fatal(d.Detail)
		}
		if result.Resource == nil {
			t.Fatal("include_resource must hydrate the resource")
		}
		if title, ok := h.stateString(result.Resource, "title"); !ok || title != result.DisplayName {
			t.Errorf("resource title %q, display name %q", title, result.DisplayName)
		}
	}
}

func TestScorecardListStopsWhenThePushStops(t *testing.T) {
	h := newScorecardHarness(t)
	h.seedMany("a", "b", "c")
	for result := range h.startList(true, 0).Results {
		_ = result
		break
	}
	if got := h.requestCount("GET"); got != 2 {
		t.Fatalf("after the first result the list must stop: want the list GET and 1 item GET, got %d GETs", got)
	}
}

func TestScorecardListSkipsDisappearedItemsAndHonoursTheLimit(t *testing.T) {
	h := newScorecardHarness(t)
	h.seedMany("a", "b", "c")
	h.port.configure(func(f *scorecardFakePort) { f.vanished = map[string]bool{"b": true} })
	results := h.list(true, 0)
	if len(results) != 2 || results[0].DisplayName != "Title of a" || results[1].DisplayName != "Title of c" {
		t.Fatalf("a scorecard that is gone must be skipped and the rest listed: %+v", results)
	}
	if limited := h.list(false, 2); len(limited) != 2 {
		t.Fatalf("limit 2 must return 2 results, got %d", len(limited))
	}
}

func TestScorecardListReportsMalformedAnswersAsDiagnostics(t *testing.T) {
	h := newScorecardHarness(t)
	h.seedMany("a")
	h.port.configure(func(f *scorecardFakePort) { f.extraList = []any{map[string]any{"title": "no identifier"}} })
	results := h.list(false, 0)
	if len(results) != 2 || scorecardHasError(results[0].Diagnostics) != nil || scorecardHasError(results[1].Diagnostics) == nil {
		t.Fatalf("an item without an identifier is an error result and the list continues: %+v", results)
	}
	h.port.configure(func(f *scorecardFakePort) { f.extraList, f.listAnswer = nil, `{"ok":true,"entities":[]}` })
	results = h.list(false, 0)
	if len(results) != 1 || scorecardHasError(results[0].Diagnostics) == nil {
		t.Fatalf("an unrecognized envelope is one error result: %+v", results)
	}
}

func TestScorecardListConfigIsValidated(t *testing.T) {
	h := newScorecardHarness(t)
	resp, err := h.listServer().ValidateListResourceConfig(context.Background(), &tfprotov6.ValidateListResourceConfigRequest{
		TypeName: scorecardTestType, Config: h.value(`{"blueprint":"bad,blueprint"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if scorecardHasError(resp.Diagnostics) == nil {
		t.Fatal("a blueprint identifier with a comma must be refused at plan")
	}
}
