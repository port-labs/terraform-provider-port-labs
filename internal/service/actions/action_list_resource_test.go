// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

type actionListHarness struct {
	t        *testing.T
	listener *actionListResource
	fake     *actionFakePort
}

func newActionListHarness(t *testing.T, fake *actionFakePort) *actionListHarness {
	t.Helper()
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)
	return &actionListHarness{t: t, fake: fake, listener: &actionListResource{client: portclient.NewClient(api.URL, "", "", "test-token")}}
}

// run lists with the given filters and returns every result; stopAfter > 0 makes push return false after that many.
func (h *actionListHarness) run(cfg map[string]any, include bool, limit int64, stopAfter int) (results []list.ListResult, pushes int) {
	h.t.Helper()
	ctx := context.Background()
	s := actionListSchema()
	req := list.ListRequest{
		Config:                 tfsdk.Config{Schema: s, Raw: actionTF(s.Type().TerraformType(ctx), cfg)},
		IncludeResource:        include,
		Limit:                  limit,
		ResourceSchema:         actionResourceSchema(ctx),
		ResourceIdentitySchema: actionIdentitySchema(),
	}
	var stream list.ListResultsStream
	h.listener.List(ctx, req, &stream)
	stream.Results(func(r list.ListResult) bool {
		pushes++
		results = append(results, r)
		return stopAfter == 0 || pushes < stopAfter
	})
	return results, pushes
}

func actionListIdentifier(t *testing.T, r list.ListResult) string {
	t.Helper()
	var id actionIdentityModel
	if diags := r.Identity.Get(context.Background(), &id); diags.HasError() {
		t.Fatalf("identity: %v", diags)
	}
	return id.Identifier.ValueString()
}

func actionPutNamed(t *testing.T, f *actionFakePort, identifier, title string) {
	t.Helper()
	body := actionBody(t, actionFixtures()[0].body)
	body["identifier"] = identifier
	if title != "" {
		body["title"] = title
	}
	f.put(body)
}

// TestActionListResource.
func TestActionListResource(t *testing.T) {
	t.Run("filters become repeated query parameters and nothing is sent when they are null", func(t *testing.T) {
		fake := newActionFakePort()
		h := newActionListHarness(t, fake)
		h.run(map[string]any{
			"action_identifiers": []any{"a", "b"}, "blueprint_identifiers": []any{"bp"}, "operations": []any{"CREATE", "DAY-2"},
			"published": true, "trigger_type": "automation", "trigger_events": []any{"RUN_CREATED"},
			"trigger_event_action_identifiers": []any{"c"}, "version": "v2",
		}, false, 0, 0)
		h.run(map[string]any{}, false, 0, 0)
		reqs := fake.all()
		if len(reqs) != 2 {
			t.Fatalf("requests = %d, want 2", len(reqs))
		}
		want := "action_identifier=a&action_identifier=b&blueprint_identifier=bp&operation=CREATE&operation=DAY-2&published=true&trigger_event=RUN_CREATED&trigger_event_action_identifier=c&trigger_type=automation&version=v2"
		if reqs[0].Query != want {
			t.Errorf("query = %q, want %q", reqs[0].Query, want)
		}
		if reqs[1].Query != "" {
			t.Errorf("query of an unfiltered list = %q, want none", reqs[1].Query)
		}
		if got := fake.count(http.MethodGet); got != 2 {
			t.Errorf("GET requests = %d, want one per list", got)
		}
	})

	t.Run("without include_resource a result carries identity and display name only", func(t *testing.T) {
		fake := newActionFakePort()
		actionPutNamed(t, fake, "example-a", "Alpha")
		actionPutNamed(t, fake, "example-b", "")
		results, _ := newActionListHarness(t, fake).run(map[string]any{}, false, 0, 0)
		if len(results) != 2 {
			t.Fatalf("results = %d, want 2", len(results))
		}
		names := map[string]string{}
		for _, r := range results {
			if r.Diagnostics.HasError() {
				t.Fatalf("result error: %v", r.Diagnostics)
			}
			if !r.Resource.Raw.IsNull() {
				t.Errorf("result for %s carries the resource although it was not asked for", actionListIdentifier(t, r))
			}
			names[actionListIdentifier(t, r)] = r.DisplayName
		}
		if names["example-a"] != "Alpha" || names["example-b"] != "example-b" {
			t.Errorf("display names = %v, want the title, or the identifier when there is none", names)
		}
	})

	t.Run("with include_resource the resource equals the flatten of the action", func(t *testing.T) {
		fake := newActionFakePort()
		fx := actionFixtures()[1]
		fake.put(actionBody(t, fx.body))
		results, _ := newActionListHarness(t, fake).run(map[string]any{"action_identifiers": []any{"example-day2"}}, true, 0, 0)
		if len(results) != 1 || results[0].Diagnostics.HasError() {
			t.Fatalf("results = %v", results)
		}
		var listed actionResourceModel
		if diags := results[0].Resource.Get(context.Background(), &listed); diags.HasError() {
			t.Fatal(diags)
		}
		want, err := flattenAction(actionDecodeAction(t, fake.get("example-day2")), "example-day2", nil)
		if err != nil {
			t.Fatal(err)
		}
		actionExpectGo(t, "listed resource", actionValuesGo(t, listed.values()), actionValuesGo(t, want))
		if !listed.Timeouts.IsNull() {
			t.Errorf("timeouts = %v, want null", listed.Timeouts)
		}
	})

	t.Run("an item without an identifier is an error result and later items are still returned", func(t *testing.T) {
		fake := newActionFakePort()
		fake.before = func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
			good := func(id string) map[string]any {
				return actionServerView(map[string]any{
					"identifier": id, "trigger": map[string]any{"type": "self-service", "operation": "CREATE", "userInputs": map[string]any{"properties": map[string]any{}}},
					"invocationMethod": map[string]any{"type": "KAFKA"},
				}, nil)
			}
			actionWriteJSON(w, 200, map[string]any{"ok": true, "actions": []any{good("example-1"), map[string]any{"title": "no identifier"}, good("example-3")}})
			return true
		}
		results, _ := newActionListHarness(t, fake).run(map[string]any{}, true, 0, 0)
		if len(results) != 3 {
			t.Fatalf("results = %d, want 3", len(results))
		}
		if !results[1].Diagnostics.HasError() || results[0].Diagnostics.HasError() || results[2].Diagnostics.HasError() {
			t.Errorf("diagnostics = %v %v %v, want an error only for the item without an identifier", results[0].Diagnostics, results[1].Diagnostics, results[2].Diagnostics)
		}
		if actionListIdentifier(t, results[2]) != "example-3" {
			t.Error("the item after the broken one was not returned")
		}
	})

	t.Run("an item that cannot be read is an error result and later items are still returned", func(t *testing.T) {
		fake := newActionFakePort()
		fake.before = func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
			ok := func(id string) map[string]any {
				return actionServerView(map[string]any{
					"identifier": id, "trigger": map[string]any{"type": "self-service", "operation": "CREATE", "userInputs": map[string]any{"properties": map[string]any{}}},
					"invocationMethod": map[string]any{"type": "KAFKA"},
				}, nil)
			}
			broken := ok("example-2")
			broken["invocationMethod"] = map[string]any{"type": "FAX"}
			actionWriteJSON(w, 200, map[string]any{"ok": true, "actions": []any{ok("example-1"), broken, ok("example-3")}})
			return true
		}
		results, _ := newActionListHarness(t, fake).run(map[string]any{}, true, 0, 0)
		if len(results) != 3 || !results[1].Diagnostics.HasError() || results[2].Diagnostics.HasError() {
			t.Fatalf("results = %v, want an error for the second item only", results)
		}
	})

	t.Run("stopping after one result pushes no more", func(t *testing.T) {
		fake := newActionFakePort()
		for _, id := range []string{"example-1", "example-2", "example-3"} {
			actionPutNamed(t, fake, id, "")
		}
		results, pushes := newActionListHarness(t, fake).run(map[string]any{}, false, 0, 1)
		if len(results) != 1 || pushes != 1 {
			t.Fatalf("results = %d, pushes = %d, want exactly 1", len(results), pushes)
		}
	})

	t.Run("the limit is respected", func(t *testing.T) {
		fake := newActionFakePort()
		for _, id := range []string{"example-1", "example-2", "example-3"} {
			actionPutNamed(t, fake, id, "")
		}
		results, _ := newActionListHarness(t, fake).run(map[string]any{}, false, 2, 0)
		if len(results) != 2 {
			t.Fatalf("results = %d, want 2", len(results))
		}
	})

	t.Run("three items are three identities, in order", func(t *testing.T) {
		fake := newActionFakePort()
		for _, id := range []string{"example-1", "example-2", "example-3"} {
			actionPutNamed(t, fake, id, "")
		}
		results, _ := newActionListHarness(t, fake).run(map[string]any{}, false, 0, 0)
		var got []string
		for _, r := range results {
			got = append(got, actionListIdentifier(t, r))
		}
		if strings.Join(got, ",") != "example-1,example-2,example-3" {
			t.Fatalf("identifiers = %v", got)
		}
	})

	for name, tc := range map[string]struct {
		before func(w http.ResponseWriter, r *http.Request, f *actionFakePort) bool
		want   string
	}{
		"a continuation key": {before: func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
			actionWriteJSON(w, 200, map[string]any{"ok": true, "actions": []any{}, "next": "abc"})
			return true
		}, want: "continuation key"},
		"an unrecognized envelope": {before: func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
			actionWriteJSON(w, 200, map[string]any{"items": []any{}})
			return true
		}, want: "empty or not recognized"},
		"a server error": {before: func(w http.ResponseWriter, _ *http.Request, _ *actionFakePort) bool {
			actionWriteError(w, 403, "forbidden", "missing scope read:actions")
			return true
		}, want: "missing scope read:actions"},
	} {
		t.Run(name+" is an error and never a partial list", func(t *testing.T) {
			fake := newActionFakePort()
			actionPutNamed(t, fake, "example-1", "")
			fake.before = tc.before
			results, _ := newActionListHarness(t, fake).run(map[string]any{}, false, 0, 0)
			if len(results) != 1 || !results[0].Diagnostics.HasError() || !strings.Contains(results[0].Diagnostics.Errors()[0].Detail(), tc.want) {
				t.Fatalf("results = %v, want one error containing %q", results, tc.want)
			}
		})
	}
}

// TestActionListResourceThroughTheServer runs the list RPC: config in, identities and display names out.
func TestActionListResourceThroughTheServer(t *testing.T) {
	fake := newActionFakePort()
	actionPutNamed(t, fake, "example-1", "One")
	actionPutNamed(t, fake, "example-2", "")
	h := newActionHarness(t, fake)
	server := h.server.(tfprotov6.ProviderServerWithListResource) //nolint:staticcheck // the only interface that carries ListResource in this plugin-go version
	stream, err := server.ListResource(context.Background(), &tfprotov6.ListResourceRequest{
		TypeName: "port_action", Config: h.dynamic(h.listSchema, actionTF(h.listSchema, map[string]any{})), IncludeResource: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for result := range stream.Results {
		actionNoErrors(t, "list result", result.Diagnostics)
		names = append(names, result.DisplayName)
		if result.Identity == nil || result.Resource == nil {
			t.Errorf("result %q lacks identity or resource", result.DisplayName)
		}
	}
	if strings.Join(names, ",") != "One,example-2" {
		t.Fatalf("display names = %v", names)
	}
}
