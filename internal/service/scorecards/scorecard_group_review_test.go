// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The probes drive the real provider server against one fake Port API that records every request and fails on any
// request outside the scorecard group operations (so enable-groups and the membership endpoints fail a probe).

func testScorecardGroupJSONEqual(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("invalid JSON %s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("invalid JSON %s: %v", want, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("JSON differs\n got: %s\nwant: %s", got, want)
	}
}

func testScorecardGroupMustApply(t *testing.T, res testScorecardGroupResult) tftypes.Value {
	t.Helper()
	if testScorecardGroupHasError(res.Diagnostics) {
		t.Fatalf("apply failed: %s", testScorecardGroupDiagText(res.Diagnostics))
	}
	return res.State
}

func TestReviewScorecardGroup_CreateReadParity(t *testing.T) {
	cases := map[string]struct {
		config  func() map[string]any
		respond func(map[string]any) map[string]any
		shape   string
	}{
		"shared": {config: func() map[string]any { return testScorecardGroupShared("grp") }, shape: "blueprints"},
		"per blueprint with equal rules": {config: func() map[string]any {
			cfg := testScorecardGroupPerBlueprint("grp")
			cfg["scorecards"] = map[string]any{
				"service": map[string]any{"rules": []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)}},
				"team":    map[string]any{"rules": []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)}},
			}
			return cfg
		}, respond: testScorecardGroupSharedForm, shape: "scorecards"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			api := newTestScorecardGroupServer(t)
			api.respond = tc.respond
			h := newTestScorecardGroupHarness(t, api)

			created := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, tc.config()))
			if created.IsNull() {
				t.Fatal("create returned no state")
			}
			read := h.Read(created, nil)
			if testScorecardGroupHasError(read.Diagnostics) {
				t.Fatal(testScorecardGroupDiagText(read.Diagnostics))
			}
			if !read.State.Equal(created) {
				t.Errorf("Read differs from Create:\nread:   %s\ncreate: %s", read.State, created)
			}
			if got := testScorecardGroupAttr(t, created, tc.shape); got == nil {
				t.Errorf("the configured shape %s is not in the state", tc.shape)
			}
			if name == "shared" {
				imported := h.ImportAndRead("grp")
				if testScorecardGroupHasError(imported.Diagnostics) {
					t.Fatal(testScorecardGroupDiagText(imported.Diagnostics))
				}
				if !testScorecardGroupSemanticallyEqual(t, imported.State, created) {
					t.Errorf("Import+Read differs from Create:\nimport: %s\ncreate: %s", imported.State, created)
				}
			}
		})
	}
}

// testScorecardGroupNormalize parses every string that holds a JSON object or array, so texts that differ only in
// key order or whitespace compare equal (jsontypes.Normalized).
func testScorecardGroupNormalize(v any) any {
	switch x := v.(type) {
	case string:
		var parsed any
		if err := json.Unmarshal([]byte(x), &parsed); err == nil {
			switch parsed.(type) {
			case map[string]any, []any:
				return parsed
			}
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = testScorecardGroupNormalize(x[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = testScorecardGroupNormalize(e)
		}
		return out
	}
	return v
}

// testScorecardGroupSemanticallyEqual compares two states, treating equal JSON as equal.
func testScorecardGroupSemanticallyEqual(t *testing.T, a, b tftypes.Value) bool {
	t.Helper()
	return reflect.DeepEqual(testScorecardGroupNormalize(testScorecardGroupGo(t, a)), testScorecardGroupNormalize(testScorecardGroupGo(t, b)))
}

func testScorecardGroupMustCreate(t *testing.T, h *testScorecardGroupHarness, attrs map[string]any) testScorecardGroupResult {
	t.Helper()
	res, _ := h.CreateOrUpdate(h.Null(), attrs, nil)
	return res
}

func TestReviewScorecardGroup_EmptyServerValues(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	delete(cfg, "levels")
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	if testScorecardGroupAttr(t, state, "levels") != nil {
		t.Fatalf("levels must be a known null when Port returns none, got %v", testScorecardGroupAttr(t, state, "levels"))
	}

	api.omitAudit = true
	api.Put("grp", map[string]any{
		"identifier":          "grp",
		"title":               "Production readiness",
		"blueprints":          []any{"service", "team"},
		"groupProperties":     map[string]any{},
		"scorecardProperties": map[string]any{},
		"groupRelations":      map[string]any{},
		"scorecardRelations":  map[string]any{},
		"filters":             map[string]any{"service": nil},
		"rules": []any{map[string]any{
			"identifier": "has-owner", "title": "Rule has-owner", "level": "Basic", "description": "", "properties": map[string]any{}, "relations": map[string]any{},
			"query": map[string]any{"combinator": "and", "conditions": []any{map[string]any{"property": "owner", "operator": "isNotEmpty"}}},
		}},
	})
	read := h.Read(state, nil)
	if testScorecardGroupHasError(read.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(read.Diagnostics))
	}
	for _, name := range []string{"group_properties", "scorecard_properties", "group_relations", "scorecard_relations", "filters", "scorecards", "levels", "created_at", "created_by", "updated_at", "updated_by"} {
		if got := testScorecardGroupAttr(t, read.State, name); got != nil {
			t.Errorf("%s should be null, got %v", name, got)
		}
	}
	rules, _ := testScorecardGroupAttr(t, read.State, "rules").([]any)
	if len(rules) != 1 {
		t.Fatalf("expected one rule, got %v", rules)
	}
	rule := rules[0].(map[string]any)
	for _, name := range []string{"description", "properties", "relations"} {
		if rule[name] != nil {
			t.Errorf("rule %s should be null, got %v", name, rule[name])
		}
	}
	encoded := testScorecardGroupJSON(t, testScorecardGroupGo(t, read.State))
	if strings.Contains(encoded, `"{}"`) || strings.Contains(encoded, `"null"`) {
		t.Errorf("state holds an empty JSON string: %s", encoded)
	}
}

func TestReviewScorecardGroup_NotFound(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))

	api.Delete("grp")
	read := h.Read(state, nil)
	if testScorecardGroupHasError(read.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(read.Diagnostics))
	}
	if !read.State.IsNull() {
		t.Errorf("state must be removed on 404, got %s", read.State)
	}
	if read.Identity != "grp" {
		t.Errorf("identity must be kept from the prior state, got %q", read.Identity)
	}
	if !testScorecardGroupDiagsContain(read.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "grp") {
		t.Errorf("expected a warning naming the group: %s", testScorecardGroupDiagText(read.Diagnostics))
	}
	if n := api.Count(http.MethodGet, "/v1/scorecard-groups/grp"); n != 1 {
		t.Errorf("Read must send one GET, got %d", n)
	}

	destroy := h.Destroy(state)
	if testScorecardGroupHasError(destroy.Diagnostics) {
		t.Errorf("Delete on 404 must succeed: %s", testScorecardGroupDiagText(destroy.Diagnostics))
	}
	if !destroy.State.IsNull() {
		t.Errorf("Delete must leave a null state")
	}
}

func TestReviewScorecardGroup_WriteBody(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	cfg["filters"] = map[string]any{"service": map[string]any{"combinator": "and", "conditions": []any{testScorecardGroupTierCondition}}}

	api.Reset()
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	calls := api.Calls()
	if len(calls) != 2 || calls[0].Method != http.MethodGet || calls[0].Path != "/v1/scorecard-groups" ||
		calls[1].Method != http.MethodPost || calls[1].Path != "/v1/scorecard-groups" || calls[1].Query != "" {
		t.Fatalf("create must send GET /v1/scorecard-groups then one POST /v1/scorecard-groups, got %+v", calls)
	}
	testScorecardGroupJSONEqual(t, string(calls[1].Body), `{
		"identifier":"grp","title":"Production readiness",
		"levels":[{"title":"Basic","color":"blue"},{"title":"Gold","color":"gold"}],
		"blueprints":["service","team"],
		"rules":[{"identifier":"has-owner","title":"Rule has-owner","level":"Basic","query":{"combinator":"and","conditions":[{"property":"owner","operator":"isNotEmpty"}]}}],
		"filters":{"service":{"combinator":"and","conditions":[{"property":"tier","operator":"=","value":"gold"}]}}}`)

	// update: one PUT with the complete body, no GET first
	cfg["title"] = "Renamed"
	delete(cfg, "filters")
	api.Reset()
	updated, _ := h.CreateOrUpdate(state, cfg, nil)
	state = testScorecardGroupMustApply(t, updated)
	calls = api.Calls()
	if len(calls) != 1 || calls[0].Method != http.MethodPut || calls[0].Path != "/v1/scorecard-groups/grp" {
		t.Fatalf("update must send exactly one PUT, got %+v", calls)
	}
	body := testScorecardGroupBody(t, calls[0])
	if _, has := body["filters"]; has {
		t.Errorf("the removed filters must be absent from the PUT body: %v", body)
	}
	if body["title"] != "Renamed" || body["levels"] == nil || body["rules"] == nil || body["blueprints"] == nil {
		t.Errorf("the PUT body must be the complete definition: %v", body)
	}

	// changing only convert_from_scorecard sends nothing
	cfg["convert_from_scorecard"] = "standalone"
	api.Reset()
	changed, plan := h.CreateOrUpdate(state, cfg, nil)
	state = testScorecardGroupMustApply(t, changed)
	if len(plan.RequiresReplace) != 0 {
		t.Errorf("convert_from_scorecard must not replace the group: %v", plan.RequiresReplace)
	}
	if calls = api.Calls(); len(calls) != 0 {
		t.Errorf("a convert_from_scorecard-only change must send no request, got %+v", calls)
	}

	api.Reset()
	destroy := h.Destroy(state)
	if testScorecardGroupHasError(destroy.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(destroy.Diagnostics))
	}
	if calls = api.Calls(); len(calls) != 1 || calls[0].Method != http.MethodDelete || calls[0].Path != "/v1/scorecard-groups/grp" {
		t.Errorf("destroy must send one DELETE, got %+v", calls)
	}

	// create from a standalone scorecard
	api.Reset()
	fromScorecard := testScorecardGroupShared("grp2")
	fromScorecard["convert_from_scorecard"] = "standalone"
	testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, fromScorecard))
	calls = api.Calls()
	if len(calls) != 2 || calls[1].Method != http.MethodPost || calls[1].Path != "/v1/scorecard-groups/from-scorecard/standalone" {
		t.Fatalf("conversion must POST to from-scorecard/standalone, got %+v", calls)
	}
	if body := testScorecardGroupBody(t, calls[1]); body["identifier"] != "grp2" || body["blueprints"] == nil {
		t.Errorf("the conversion body must be the complete definition: %v", body)
	}
}

func TestReviewScorecardGroup_WriteBodyDefaultLevels(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	api.defaultLevels = true
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	delete(cfg, "levels")
	cfg["rules"] = []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)}

	api.Reset()
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	if body := testScorecardGroupBody(t, api.Calls()[1]); body["levels"] != nil {
		t.Errorf("an unconfigured level list must be omitted on create: %v", body["levels"])
	}
	if levels, _ := testScorecardGroupAttr(t, state, "levels").([]any); len(levels) != 4 {
		t.Fatalf("the default levels must be stored, got %v", testScorecardGroupAttr(t, state, "levels"))
	}

	cfg["title"] = "Renamed"
	api.Reset()
	res, _ := h.CreateOrUpdate(state, cfg, nil)
	testScorecardGroupMustApply(t, res)
	body := testScorecardGroupBody(t, api.Calls()[0])
	if levels, _ := body["levels"].([]any); len(levels) != 4 {
		t.Errorf("an update must send the levels of the prior state, got %v", body["levels"])
	}
}

func TestReviewScorecardGroup_MinimalConfig(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)

	diags := h.Validate(h.Config(map[string]any{"identifier": "grp", "title": "Group"}))
	if !testScorecardGroupHasError(diags) || !testScorecardGroupDiagsContain(diags, tfprotov6.DiagnosticSeverityError, "blueprints") ||
		!testScorecardGroupDiagsContain(diags, tfprotov6.DiagnosticSeverityError, "scorecards") {
		t.Errorf("identifier and title alone must fail naming blueprints and scorecards: %s", testScorecardGroupDiagText(diags))
	}

	minimalShared := map[string]any{
		"identifier": "grp", "title": "Group", "blueprints": []any{"service"},
		"rules": []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)},
	}
	minimalMember := map[string]any{
		"identifier": "grp2", "title": "Group",
		"scorecards": map[string]any{"service": map[string]any{"rules": []any{testScorecardGroupRule("has-owner", "Basic", testScorecardGroupOwnerCondition)}}},
	}
	for name, cfg := range map[string]map[string]any{"shared": minimalShared, "per blueprint": minimalMember} {
		if diags := h.Validate(h.Config(cfg)); testScorecardGroupHasError(diags) {
			t.Errorf("%s: validation failed: %s", name, testScorecardGroupDiagText(diags))
		}
		res, plan := h.CreateOrUpdate(h.Null(), cfg, nil)
		if testScorecardGroupHasError(plan.Diagnostics) || testScorecardGroupHasError(res.Diagnostics) {
			t.Errorf("%s: plan or apply failed: %s %s", name, testScorecardGroupDiagText(plan.Diagnostics), testScorecardGroupDiagText(res.Diagnostics))
		}
	}

	if diags := h.ValidateData(map[string]any{"identifier": "grp"}); testScorecardGroupHasError(diags) {
		t.Errorf("data source validation failed: %s", testScorecardGroupDiagText(diags))
	}
	state, dsDiags := h.ReadData(map[string]any{"identifier": "grp"})
	if testScorecardGroupHasError(dsDiags) {
		t.Fatalf("data source read failed: %s", testScorecardGroupDiagText(dsDiags))
	}
	if testScorecardGroupAttr(t, state, "title") != "Group" {
		t.Errorf("data source title = %v", testScorecardGroupAttr(t, state, "title"))
	}
}

func TestReviewScorecardGroup_FeatureDisabled(t *testing.T) {
	cases := map[string]func(testScorecardGroupCall) (int, any, bool){
		"403 disabled": func(c testScorecardGroupCall) (int, any, bool) {
			return http.StatusForbidden, map[string]any{"ok": false, "error": "scorecard_groups_disabled", "message": "Scorecard groups are disabled"}, true
		},
		"404 blueprint missing": func(c testScorecardGroupCall) (int, any, bool) {
			return http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "Blueprint with identifier \"_scorecard_group\" was not found"}, true
		},
		"401": func(c testScorecardGroupCall) (int, any, bool) {
			return http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized", "message": "Unauthorized"}, true
		},
	}
	for name, override := range cases {
		t.Run(name, func(t *testing.T) {
			api := newTestScorecardGroupServer(t)
			api.override = override
			h := newTestScorecardGroupHarness(t, api)
			res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
			if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "Scorecard groups are not enabled") {
				t.Fatalf("expected the not-enabled error: %s", testScorecardGroupDiagText(res.Diagnostics))
			}
			text := testScorecardGroupDiagText(res.Diagnostics)
			for _, want := range []string{"enable-groups", "trace-test"} {
				if !strings.Contains(text, want) {
					t.Errorf("the error must mention %q: %s", want, text)
				}
			}
			if n := api.Count(http.MethodPost, "/v1/scorecard-groups"); n != 0 {
				t.Errorf("no POST may be sent, got %d", n)
			}
			if res.State.Type() != nil && !res.State.IsNull() {
				t.Errorf("no state may be written: %s", res.State)
			}
		})
	}
}

func TestReviewScorecardGroup_Disband(t *testing.T) {
	shrunk := func() map[string]any {
		cfg := testScorecardGroupShared("grp")
		cfg["blueprints"] = []any{"service"}
		return cfg
	}
	cases := map[string]func(api *testScorecardGroupServer){
		"null group": func(api *testScorecardGroupServer) {
			api.override = func(c testScorecardGroupCall) (int, any, bool) {
				if c.Method == http.MethodPut {
					api.Delete("grp")
					return http.StatusOK, map[string]any{"ok": true, "scorecardGroup": nil}, true
				}
				return 0, nil, false
			}
		},
		"empty body then 404": func(api *testScorecardGroupServer) {
			api.override = func(c testScorecardGroupCall) (int, any, bool) {
				if c.Method == http.MethodPut {
					api.Delete("grp")
					return http.StatusOK, map[string]any{}, true
				}
				return 0, nil, false
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			api := newTestScorecardGroupServer(t)
			h := newTestScorecardGroupHarness(t, api)
			state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))
			setup(api)

			res, plan := h.CreateOrUpdate(state, shrunk(), nil)
			if !testScorecardGroupDiagsContain(plan.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "disband") {
				t.Errorf("the plan must warn that shrinking can disband the group: %s", testScorecardGroupDiagText(plan.Diagnostics))
			}
			next := testScorecardGroupMustApply(t, res)
			if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "service_grp") {
				t.Errorf("the apply must warn naming the remaining scorecard service_grp: %s", testScorecardGroupDiagText(res.Diagnostics))
			}
			if got := testScorecardGroupAttr(t, next, "blueprints"); !reflect.DeepEqual(got, []any{"service"}) {
				t.Errorf("state must equal the plan, blueprints = %v", got)
			}
			read := h.Read(next, nil)
			if !read.State.IsNull() || !testScorecardGroupDiagsContain(read.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "grp") {
				t.Errorf("the next Read must remove the group with a warning: %s", testScorecardGroupDiagText(read.Diagnostics))
			}
		})
	}

	t.Run("group kept", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))
		res, _ := h.CreateOrUpdate(state, shrunk(), nil)
		next := testScorecardGroupMustApply(t, res)
		if testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "disbanded") {
			t.Errorf("no disband warning when Port keeps the group")
		}
		if read := h.Read(next, nil); read.State.IsNull() {
			t.Errorf("the group must stay in the state")
		}
	})
}

func TestReviewScorecardGroup_ConvertFromScorecard(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	cfg["convert_from_scorecard"] = "service_standalone"

	api.Reset()
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	if api.Count(http.MethodPost, "/v1/scorecard-groups/from-scorecard/service_standalone") != 1 {
		t.Fatalf("expected a POST to from-scorecard/service_standalone, got %+v", api.Calls())
	}
	if got := testScorecardGroupAttr(t, state, "convert_from_scorecard"); got != "service_standalone" {
		t.Errorf("convert_from_scorecard = %v", got)
	}
	read := h.Read(state, nil)
	if got := testScorecardGroupAttr(t, read.State, "convert_from_scorecard"); got != "service_standalone" {
		t.Errorf("Read must keep convert_from_scorecard, got %v", got)
	}
	imported := h.ImportAndRead("grp")
	if got := testScorecardGroupAttr(t, imported.State, "convert_from_scorecard"); got != nil {
		t.Errorf("import must leave convert_from_scorecard null, got %v", got)
	}

	cfg["convert_from_scorecard"] = "other"
	api.Reset()
	res, plan := h.CreateOrUpdate(state, cfg, nil)
	if len(plan.RequiresReplace) != 0 {
		t.Errorf("changing convert_from_scorecard must not replace: %v", plan.RequiresReplace)
	}
	if !testScorecardGroupDiagsContain(plan.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "create only") {
		t.Errorf("expected a create-only warning in the plan: %s", testScorecardGroupDiagText(plan.Diagnostics))
	}
	testScorecardGroupMustApply(t, res)
	if len(api.Calls()) != 0 {
		t.Errorf("no request is sent for a convert_from_scorecard change: %+v", api.Calls())
	}

	// a missing source scorecard
	api2 := newTestScorecardGroupServer(t)
	api2.override = func(c testScorecardGroupCall) (int, any, bool) {
		if c.Method == http.MethodPost && strings.Contains(c.Path, "from-scorecard") {
			return http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "Scorecard missing was not found"}, true
		}
		return 0, nil, false
	}
	h2 := newTestScorecardGroupHarness(t, api2)
	cfg2 := testScorecardGroupShared("grp")
	cfg2["convert_from_scorecard"] = "missing"
	res2, _ := h2.CreateOrUpdate(h2.Null(), cfg2, nil)
	found := false
	for _, d := range res2.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError && d.Attribute != nil && strings.Contains(d.Attribute.String(), "convert_from_scorecard") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected an attribute error at convert_from_scorecard: %s", testScorecardGroupDiagText(res2.Diagnostics))
	}
}

func TestReviewScorecardGroup_WriteErrorAttribution(t *testing.T) {
	attributeOf := func(diags []*tfprotov6.Diagnostic) string {
		for _, d := range diags {
			if d.Severity == tfprotov6.DiagnosticSeverityError && d.Attribute != nil {
				return d.Attribute.String()
			}
		}
		return ""
	}
	postOverride := func(status int, body any) func(testScorecardGroupCall) (int, any, bool) {
		return func(c testScorecardGroupCall) (int, any, bool) {
			if c.Method == http.MethodPost {
				return status, body, true
			}
			return 0, nil, false
		}
	}

	t.Run("422 with details path", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		api.override = postOverride(422, map[string]any{"ok": false, "error": "invalid_request", "message": "Unknown property x", "details": map[string]any{"path": "groupProperties.x"}})
		h := newTestScorecardGroupHarness(t, api)
		res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
		if got := attributeOf(res.Diagnostics); !strings.Contains(got, "group_properties") {
			t.Errorf("expected an attribute error at group_properties, got %q: %s", got, testScorecardGroupDiagText(res.Diagnostics))
		}
	})
	t.Run("422 without details", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		api.override = postOverride(422, map[string]any{"ok": false, "error": "invalid_request", "message": "Something is off"})
		h := newTestScorecardGroupHarness(t, api)
		res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
		text := testScorecardGroupDiagText(res.Diagnostics)
		if attributeOf(res.Diagnostics) != "" || !strings.Contains(text, "Something is off") || !strings.Contains(text, "trace-test") {
			t.Errorf("expected a general error with message and trace id: %s", text)
		}
	})
	t.Run("409 conflict", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		api.Put("grp", map[string]any{"identifier": "grp", "title": "existing"})
		h := newTestScorecardGroupHarness(t, api)
		res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
		if got := attributeOf(res.Diagnostics); !strings.Contains(got, "identifier") || !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "terraform import port_scorecard_group.<name> grp") {
			t.Errorf("expected an identifier error with the import command: %s", testScorecardGroupDiagText(res.Diagnostics))
		}
	})
	t.Run("PUT 403 disabled", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))
		api.override = func(c testScorecardGroupCall) (int, any, bool) {
			if c.Method == http.MethodPut {
				return 403, map[string]any{"ok": false, "error": "scorecard_groups_disabled", "message": "disabled"}, true
			}
			return 0, nil, false
		}
		cfg := testScorecardGroupShared("grp")
		cfg["title"] = "Renamed"
		res, _ := h.CreateOrUpdate(state, cfg, nil)
		if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "enable-groups") {
			t.Errorf("expected the admin step: %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		if !res.State.Equal(state) {
			t.Errorf("an update error must keep the prior state")
		}
	})
	t.Run("503 and nothing created", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		api.override = postOverride(503, map[string]any{"ok": false, "error": "unavailable", "message": "try later"})
		h := newTestScorecardGroupHarness(t, api)
		res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
		if !testScorecardGroupHasError(res.Diagnostics) || !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "try later") {
			t.Errorf("expected the original error: %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		if n := api.Count(http.MethodPost, "/v1/scorecard-groups"); n != 1 {
			t.Errorf("the POST must be sent exactly once, got %d", n)
		}
		if n := api.Count(http.MethodGet, "/v1/scorecard-groups/grp"); n != 1 {
			t.Errorf("exactly one read-back GET is expected, got %d", n)
		}
	})
	t.Run("503 and created", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		api.override = func(c testScorecardGroupCall) (int, any, bool) {
			if c.Method == http.MethodPost {
				api.Put("grp", map[string]any{"identifier": "grp", "title": "someone else"})
				return 503, map[string]any{"ok": false, "error": "unavailable", "message": "try later"}, true
			}
			return 0, nil, false
		}
		h := newTestScorecardGroupHarness(t, api)
		res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
		if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "may have been created") {
			t.Errorf("expected the may-have-been-created error: %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		if n := api.Count(http.MethodPost, "/v1/scorecard-groups"); n != 1 {
			t.Errorf("no second POST may be sent, got %d", n)
		}
		if !res.State.IsNull() {
			t.Errorf("no state may be written")
		}
		if got := api.Group("grp")["title"]; got != "someone else" {
			t.Errorf("the existing group must not be touched, title = %v", got)
		}
	})
}

func TestReviewScorecardGroup_DataSource(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"shared":        testScorecardGroupShared("grp"),
		"per blueprint": testScorecardGroupPerBlueprint("grp"),
	} {
		t.Run(name, func(t *testing.T) {
			api := newTestScorecardGroupServer(t)
			api.respond = func(stored map[string]any) map[string]any {
				out := map[string]any{}
				for k, v := range stored {
					out[k] = v
				}
				out["groupProperties"] = map[string]any{"a": 1.0, "b": "x"}
				out["groupRelations"] = map[string]any{"$team": []any{"team-a"}}
				return out
			}
			h := newTestScorecardGroupHarness(t, api)
			testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))

			imported := h.ImportAndRead("grp")
			ds, diags := h.ReadData(map[string]any{"identifier": "grp"})
			if testScorecardGroupHasError(diags) {
				t.Fatal(testScorecardGroupDiagText(diags))
			}
			resourceAttrs := testScorecardGroupGo(t, imported.State).(map[string]any)
			dataAttrs := testScorecardGroupGo(t, ds).(map[string]any)
			for key, want := range dataAttrs {
				if !reflect.DeepEqual(want, resourceAttrs[key]) {
					t.Errorf("%s: data source %v != resource import %v", key, want, resourceAttrs[key])
				}
			}
			if dataAttrs["group_properties"] == nil || dataAttrs["group_relations"] == nil {
				t.Errorf("the data source must expose every returned key: %v", dataAttrs)
			}
		})
	}

	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	_, diags := h.ReadData(map[string]any{"identifier": "missing-group"})
	if !testScorecardGroupDiagsContain(diags, tfprotov6.DiagnosticSeverityError, "Scorecard group not found") ||
		!testScorecardGroupDiagsContain(diags, tfprotov6.DiagnosticSeverityError, "missing-group") {
		t.Errorf("expected a not-found error naming the identifier: %s", testScorecardGroupDiagText(diags))
	}
}

// testScorecardGroupStoredRule is a rule as Port stores it (conditions as objects), with optional property and
// relation maps.
func testScorecardGroupStoredRule(identifier string, properties, relations map[string]any) map[string]any {
	rule := map[string]any{
		"identifier": identifier, "title": "Rule " + identifier, "level": "Basic",
		"query": map[string]any{"combinator": "and", "conditions": []any{map[string]any{"property": "owner", "operator": "isNotEmpty"}}},
	}
	if properties != nil {
		rule["properties"] = properties
	}
	if relations != nil {
		rule["relations"] = relations
	}
	return rule
}

func testScorecardGroupStoredShared(identifier string, rules []any) map[string]any {
	return map[string]any{
		"identifier": identifier, "title": "Production readiness",
		"levels":     []any{map[string]any{"title": "Basic", "color": "blue"}, map[string]any{"title": "Gold", "color": "gold"}},
		"blueprints": []any{"service", "team"},
		"rules":      rules,
	}
}

// testScorecardGroupClone deep-copies JSON-like values.
func testScorecardGroupClone(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

// testScorecardGroupFirstRule returns the only rule of a shared state, as nested Go values.
func testScorecardGroupFirstRule(t *testing.T, state tftypes.Value) map[string]any {
	t.Helper()
	rules, _ := testScorecardGroupAttr(t, state, "rules").([]any)
	if len(rules) != 1 {
		t.Fatalf("expected one rule in the state, got %v", rules)
	}
	return rules[0].(map[string]any)
}

// A configured key that Port accepts with a 2xx and then drops (live Port does this for a property key that does not
// exist on _scorecard_group, jira-TF-59-54) fails the apply at the map attribute, never reports success, and the state
// holds only what Port kept.
func TestReviewScorecardGroup_DroppedUnknownKeyFailsApply(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	cfg["group_properties"] = `{"a":1}`
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	api.respond = func(stored map[string]any) map[string]any {
		if current, ok := stored["groupProperties"].(map[string]any); ok {
			delete(current, "ghost")
		}
		return stored
	}
	next := testScorecardGroupShared("grp")
	next["group_properties"] = `{"a":1,"ghost":1}`
	res, _ := h.CreateOrUpdate(state, next, nil)
	found := false
	for _, d := range res.Diagnostics {
		if d.Attribute != nil && d.Attribute.String() == `AttributeName("group_properties")` &&
			d.Summary == "Port stored a different scorecard group configuration" &&
			strings.Contains(d.Detail, `Port did not keep key "ghost" in group_properties.`) &&
			!strings.Contains(d.Detail, `key "a"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an error at group_properties that names the key ghost (and only it), got: %s", testScorecardGroupDiagText(res.Diagnostics))
	}
	if got := testScorecardGroupAttr(t, res.State, "group_properties"); got != `{"a":1}` {
		t.Errorf("the state must hold only what Port kept, got %v", got)
	}
}

func TestReviewScorecardGroup_PlanTimeValidation(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	filter := map[string]any{"combinator": "and", "conditions": []any{testScorecardGroupTierCondition}}
	mutate := func(base map[string]any, f func(map[string]any)) map[string]any {
		out := map[string]any{}
		for k, v := range base {
			out[k] = v
		}
		f(out)
		return out
	}
	shared, perBlueprint := testScorecardGroupShared("grp"), testScorecardGroupPerBlueprint("grp")
	cases := map[string]map[string]any{
		"both shapes":                 mutate(shared, func(c map[string]any) { c["scorecards"] = perBlueprint["scorecards"] }),
		"neither shape":               {"identifier": "grp", "title": "t"},
		"filters with scorecards":     mutate(perBlueprint, func(c map[string]any) { c["filters"] = map[string]any{"service": filter} }),
		"blueprints without rules":    {"identifier": "grp", "title": "t", "blueprints": []any{"service"}},
		"rules without blueprints":    mutate(perBlueprint, func(c map[string]any) { c["rules"] = shared["rules"] }),
		"filter key not in the group": mutate(shared, func(c map[string]any) { c["filters"] = map[string]any{"other": filter} }),
		"bad condition": mutate(shared, func(c map[string]any) {
			c["rules"] = []any{testScorecardGroupRule("has-owner", "Basic", `{"property":"x","operator":"isEmpty","value":1}`)}
		}),
		"condition is not JSON": mutate(shared, func(c map[string]any) {
			c["rules"] = []any{testScorecardGroupRule("has-owner", "Basic", "not json")}
		}),
		"filter condition is not JSON": mutate(shared, func(c map[string]any) {
			c["filters"] = map[string]any{"service": map[string]any{"combinator": "and", "conditions": []any{"not json"}}}
		}),
		"member rule condition is not JSON": mutate(perBlueprint, func(c map[string]any) {
			c["scorecards"] = map[string]any{"service": map[string]any{"rules": []any{testScorecardGroupRule("has-owner", "Basic", "not json")}}}
		}),
		"rule level not configured": mutate(shared, func(c map[string]any) {
			c["rules"] = []any{testScorecardGroupRule("has-owner", "Platinum", testScorecardGroupOwnerCondition)}
		}),
		"duplicate rule identifiers": mutate(shared, func(c map[string]any) {
			c["rules"] = []any{testScorecardGroupRule("dup", "Basic", testScorecardGroupOwnerCondition), testScorecardGroupRule("dup", "Gold", testScorecardGroupOwnerCondition)}
		}),
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if diags := h.Validate(h.Config(cfg)); !testScorecardGroupHasError(diags) {
				t.Errorf("expected a validation error")
			}
		})
	}
	if calls := api.Calls(); len(calls) != 0 {
		t.Errorf("plan-time validation must send no request, got %+v", calls)
	}
}

// testScorecardGroupReorderRules answers every rule list in an order that differs from the request, like a Port that
// does not keep the order of rules. mode "desc" sorts by identifier, descending; mode "rotate" rotates the list by
// one more place on each answer.
func testScorecardGroupReorderRules(mode string) func(map[string]any) map[string]any {
	calls := 0
	reorder := func(rules any) any {
		list, ok := rules.([]any)
		if !ok || len(list) < 2 {
			return rules
		}
		out := append([]any(nil), list...)
		switch mode {
		case "desc":
			sort.Slice(out, func(i, j int) bool {
				return out[i].(map[string]any)["identifier"].(string) > out[j].(map[string]any)["identifier"].(string)
			})
		case "rotate":
			shift := calls%(len(out)-1) + 1
			out = append(out[shift:], out[:shift]...)
		}
		return out
	}
	return func(stored map[string]any) map[string]any {
		calls++
		out := map[string]any{}
		for k, v := range stored {
			out[k] = v
		}
		if rules, ok := out["rules"]; ok {
			out["rules"] = reorder(rules)
		}
		if scorecards, ok := out["scorecards"].(map[string]any); ok {
			members := map[string]any{}
			for blueprint, member := range scorecards {
				copied := map[string]any{}
				for k, v := range member.(map[string]any) {
					copied[k] = v
				}
				if rules, has := copied["rules"]; has {
					copied["rules"] = reorder(rules)
				}
				members[blueprint] = copied
			}
			out["scorecards"] = members
		}
		return out
	}
}

// testScorecardGroupSortedCondition is a condition in the canonical key order Terraform's jsonencode produces, so
// the text of an imported group equals the text in the configuration byte for byte, as ImportStateVerify requires.
const (
	testScorecardGroupSortedOwnerCondition = `{"operator":"isNotEmpty","property":"owner"}`
	testScorecardGroupSortedTierCondition  = `{"operator":"=","property":"tier","value":"gold"}`
)

// testScorecardGroupThreeRules lists three rules in the given order. A rule's content depends only on its
// identifier (the rules ending in b or y check the tier, the others the owner), so listing the same identifiers in
// another order is the same set.
func testScorecardGroupThreeRules(first, second, third string) []any {
	rule := func(identifier string) any {
		condition := testScorecardGroupSortedOwnerCondition
		if strings.HasSuffix(identifier, "b") || strings.HasSuffix(identifier, "y") {
			condition = testScorecardGroupSortedTierCondition
		}
		return testScorecardGroupRule(identifier, "Gold", condition)
	}
	return []any{rule(first), rule(second), rule(third)}
}

// V-P14 (Review F-2): Port does not keep the order of rules, so create, read, import and the data source must agree
// for any order Port answers with.
func TestReviewScorecardGroup_RuleOrder(t *testing.T) {
	twoConditions := func(rules []any) []any {
		// rule-b has two conditions (G8.b: their order is kept).
		for _, rule := range rules {
			if rule.(map[string]any)["identifier"] == "rule-b" {
				query := rule.(map[string]any)["query"].(map[string]any)
				query["conditions"] = []any{testScorecardGroupSortedOwnerCondition, testScorecardGroupSortedTierCondition}
			}
		}
		return rules
	}
	sharedConfig := func(rules []any) map[string]any {
		cfg := testScorecardGroupShared("grp")
		cfg["rules"] = rules
		return cfg
	}
	perBlueprintConfig := func(service, team []any) map[string]any {
		cfg := testScorecardGroupPerBlueprint("grp")
		cfg["scorecards"] = map[string]any{
			"service": map[string]any{"rules": service},
			"team":    map[string]any{"rules": team},
		}
		return cfg
	}
	shapes := map[string]struct {
		config  func() map[string]any
		reorder func() map[string]any // the same configuration with the rules listed in another order
	}{
		"shared": {
			config: func() map[string]any {
				return sharedConfig(twoConditions(testScorecardGroupThreeRules("rule-b", "rule-c", "rule-a")))
			},
			reorder: func() map[string]any {
				return sharedConfig(twoConditions(testScorecardGroupThreeRules("rule-a", "rule-b", "rule-c")))
			},
		},
		"per blueprint": {
			config: func() map[string]any {
				return perBlueprintConfig(twoConditions(testScorecardGroupThreeRules("rule-b", "rule-c", "rule-a")), testScorecardGroupThreeRules("rule-y", "rule-z", "rule-x"))
			},
			reorder: func() map[string]any {
				return perBlueprintConfig(twoConditions(testScorecardGroupThreeRules("rule-c", "rule-a", "rule-b")), testScorecardGroupThreeRules("rule-x", "rule-y", "rule-z"))
			},
		},
	}
	for shapeName, shape := range shapes {
		for _, mode := range []string{"desc", "rotate"} {
			t.Run(shapeName+" answered "+mode, func(t *testing.T) {
				api := newTestScorecardGroupServer(t)
				api.respond = testScorecardGroupReorderRules(mode)
				h := newTestScorecardGroupHarness(t, api)

				created := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, shape.config()))
				read := h.Read(created, nil)
				if testScorecardGroupHasError(read.Diagnostics) {
					t.Fatal(testScorecardGroupDiagText(read.Diagnostics))
				}
				imported := h.ImportAndRead("grp")
				if testScorecardGroupHasError(imported.Diagnostics) {
					t.Fatal(testScorecardGroupDiagText(imported.Diagnostics))
				}

				// (1) create, read and import give the same state, compared value by value with no ignore list
				// (the comparison ImportStateVerify makes: exact text, no JSON normalisation).
				want := testScorecardGroupGo(t, created)
				if got := testScorecardGroupGo(t, read.State); !reflect.DeepEqual(got, want) {
					t.Errorf("Read differs from Create:\n read:   %v\n create: %v", got, want)
				}
				if got := testScorecardGroupGo(t, imported.State); !reflect.DeepEqual(got, want) {
					t.Errorf("Import+Read differs from Create:\n import: %v\n create: %v", got, want)
				}

				// (2) planning the configuration against the imported state changes nothing (the Noop import plan).
				h.ExpectEmptyPlan(imported.State, shape.config(), imported.Private)

				// (3) the same rules listed in another order change nothing and send no request.
				api.Reset()
				h.ExpectEmptyPlan(created, shape.reorder(), nil)
				h.ExpectEmptyPlan(imported.State, shape.reorder(), imported.Private)
				if calls := api.Calls(); len(calls) != 0 {
					t.Errorf("reordering rules must not send a request, got %+v", calls)
				}

				// (4) the data source equals the resource's import projection.
				ds, diags := h.ReadData(map[string]any{"identifier": "grp"})
				if testScorecardGroupHasError(diags) {
					t.Fatal(testScorecardGroupDiagText(diags))
				}
				dataAttrs := testScorecardGroupGo(t, ds).(map[string]any)
				resourceAttrs := testScorecardGroupGo(t, imported.State).(map[string]any)
				for _, key := range []string{"rules", "scorecards", "blueprints", "levels"} {
					if !reflect.DeepEqual(dataAttrs[key], resourceAttrs[key]) {
						t.Errorf("%s: data source %v != resource import %v", key, dataAttrs[key], resourceAttrs[key])
					}
				}
			})
		}
	}
}

// V-U1: rules are sent sorted by identifier, whatever the order of the set.
func TestReviewScorecardGroup_RulesSentSorted(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	cfg["rules"] = testScorecardGroupThreeRules("rule-b", "rule-c", "rule-a")
	testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	var posts []testScorecardGroupCall
	for _, call := range api.Calls() {
		if call.Method == http.MethodPost {
			posts = append(posts, call)
		}
	}
	if len(posts) != 1 {
		t.Fatalf("expected one POST, got %d", len(posts))
	}
	var identifiers []string
	for _, rule := range testScorecardGroupBody(t, posts[0])["rules"].([]any) {
		identifiers = append(identifiers, rule.(map[string]any)["identifier"].(string))
	}
	if !reflect.DeepEqual(identifiers, []string{"rule-a", "rule-b", "rule-c"}) {
		t.Errorf("rules must be sent sorted by identifier, got %v", identifiers)
	}
}

// ---- V-P20 invariant: what a PUT may take away from a map ----

func testScorecardGroupNonEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	}
	return true
}

// testScorecardGroupKeySet returns the keys of a JSON map given as a Go map or as the JSON text of a state attribute.
func testScorecardGroupKeySet(v any) map[string]bool {
	out := map[string]bool{}
	if text, ok := v.(string); ok {
		var m map[string]any
		if json.Unmarshal([]byte(text), &m) != nil {
			return out
		}
		v = m
	}
	if m, ok := v.(map[string]any); ok {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

func testScorecardGroupAsText(v any) string {
	text, _ := v.(string)
	return text
}

// testScorecardGroupSnapshot deep-copies the group the fake Port holds.
func testScorecardGroupSnapshot(api *testScorecardGroupServer, identifier string) map[string]any {
	api.mu.Lock()
	defer api.mu.Unlock()
	group, _ := testScorecardGroupClone(api.groups[identifier]).(map[string]any)
	return group
}

// testScorecardGroupPutInvariant checks one PUT against what Port held before it (V-P20): for every map in the body,
// (server keys before) - (body keys) is a subset of (prior state keys - planned keys). A map absent from the body is
// left as Port holds it by the fake; a rule map absent from a sent rule is cleared by the fake.
func testScorecardGroupPutInvariant(t *testing.T, before map[string]any, call testScorecardGroupCall, prior, planned tftypes.Value) {
	t.Helper()
	body := testScorecardGroupBody(t, call)
	check := func(where string, held, sent any, priorKeys, plannedKeys any) {
		t.Helper()
		sentKeys, pk, nk := testScorecardGroupKeySet(sent), testScorecardGroupKeySet(priorKeys), testScorecardGroupKeySet(plannedKeys)
		heldKeys, _ := held.(map[string]any)
		for k, v := range heldKeys {
			if !testScorecardGroupNonEmpty(v) || sentKeys[k] {
				continue
			}
			if !pk[k] || nk[k] {
				t.Errorf("PUT invariant: %s: the body leaves out key %q that Port holds, but the plan does not remove it (prior has it: %v, planned has it: %v)", where, k, pk[k], nk[k])
			}
		}
	}
	for key, attribute := range map[string]string{
		"groupProperties": "group_properties", "scorecardProperties": "scorecard_properties",
		"groupRelations": "group_relations", "scorecardRelations": "scorecard_relations",
	} {
		if sent, has := body[key]; has {
			check(attribute, before[key], sent, testScorecardGroupAttr(t, prior, attribute), testScorecardGroupAttr(t, planned, attribute))
		}
	}
	stateRules := func(state tftypes.Value, container string) map[any]map[string]any {
		out := map[any]map[string]any{}
		var list []any
		if container == "" {
			list, _ = testScorecardGroupAttr(t, state, "rules").([]any)
		} else {
			members, _ := testScorecardGroupAttr(t, state, "scorecards").(map[string]any)
			member, _ := members[container].(map[string]any)
			list, _ = member["rules"].([]any)
		}
		for _, item := range list {
			if rule, ok := item.(map[string]any); ok {
				out[rule["identifier"]] = rule
			}
		}
		return out
	}
	heldLists := testScorecardGroupRuleLists(before)
	for container, sentRules := range testScorecardGroupRuleLists(body) {
		held := map[any]map[string]any{}
		for _, item := range heldLists[container] {
			if rule, ok := item.(map[string]any); ok {
				held[rule["identifier"]] = rule
			}
		}
		priorRules, plannedRules := stateRules(prior, container), stateRules(planned, container)
		for _, item := range sentRules {
			rule, ok := item.(map[string]any)
			if !ok {
				continue
			}
			// Port clears a rule map that the rule leaves out (jira-TF-59-66), so a rule map is checked whether or
			// not the body carries it.
			for _, field := range []string{"properties", "relations"} {
				check(fmt.Sprintf("rule %v %s", rule["identifier"], field), held[rule["identifier"]][field], rule[field],
					priorRules[rule["identifier"]][field], plannedRules[rule["identifier"]][field])
			}
		}
	}
}

// testScorecardGroupUpdate plans and applies an update the way Terraform does, records the writes and checks the
// V-P20 invariant on every PUT.
func testScorecardGroupUpdate(t *testing.T, h *testScorecardGroupHarness, api *testScorecardGroupServer, identifier string,
	prior tftypes.Value, cfg map[string]any, private []byte) (testScorecardGroupResult, testScorecardGroupPlan, []testScorecardGroupCall) {
	t.Helper()
	before := testScorecardGroupSnapshot(api, identifier)
	api.Reset()
	res, plan := h.CreateOrUpdate(prior, cfg, private)
	writes := api.Writes()
	for _, call := range writes {
		if call.Method == http.MethodPut {
			testScorecardGroupPutInvariant(t, before, call, prior, plan.Planned)
		}
	}
	return res, plan, writes
}

// testScorecardGroupOnePut fails unless the writes are exactly one PUT, and returns its body.
func testScorecardGroupOnePut(t *testing.T, writes []testScorecardGroupCall) map[string]any {
	t.Helper()
	if len(writes) != 1 || writes[0].Method != http.MethodPut {
		t.Fatalf("expected exactly one PUT, got %+v", writes)
	}
	return testScorecardGroupBody(t, writes[0])
}

// testScorecardGroupMemberRule returns a rule of a member of the state by identifier.
func testScorecardGroupMemberRule(t *testing.T, state tftypes.Value, blueprint, identifier string) map[string]any {
	t.Helper()
	members, _ := testScorecardGroupAttr(t, state, "scorecards").(map[string]any)
	member, _ := members[blueprint].(map[string]any)
	rules, _ := member["rules"].([]any)
	for _, item := range rules {
		if rule, ok := item.(map[string]any); ok && rule["identifier"] == identifier {
			return rule
		}
	}
	t.Fatalf("rule %q not found in member %q of %v", identifier, blueprint, members)
	return nil
}

// V-P3: the volatile parts of the response are not drift, and the maps mirror what Port holds: a map the
// configuration does not set shows the keys Port holds and never causes a plan; a configured map that Port answers
// with an extra key fails the apply naming the key.
func TestReviewScorecardGroup_VolatileValues(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	api.respond = func(stored map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range stored {
			out[k] = v
		}
		out["groupProperties"] = map[string]any{"ext": "x"}
		out["groupRelations"] = map[string]any{"$team": []any{"t"}}
		return out
	}
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))

	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "group_properties")), `{"ext":"x"}`)
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "group_relations")), `{"$team":["t"]}`)
	read := h.Read(state, nil)
	if !read.State.Equal(state) {
		t.Errorf("Read changed the state:\n%s\n%s", read.State, state)
	}
	h.ExpectEmptyPlan(state, cfg, nil)

	cfg["title"] = "Renamed"
	plan := h.Plan(state, h.Config(cfg), nil)
	if testScorecardGroupHasError(plan.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(plan.Diagnostics))
	}
	if _, unknown := testScorecardGroupAttr(t, plan.Planned, "updated_at").(testScorecardGroupUnknown); !unknown {
		t.Errorf("updated_at must be unknown on update, got %v", testScorecardGroupAttr(t, plan.Planned, "updated_at"))
	}
	if _, unknown := testScorecardGroupAttr(t, plan.Planned, "updated_by").(testScorecardGroupUnknown); !unknown {
		t.Errorf("updated_by must be unknown on update")
	}
	if got, want := testScorecardGroupAttr(t, plan.Planned, "created_at"), testScorecardGroupAttr(t, state, "created_at"); got != want {
		t.Errorf("created_at is not stable: %v != %v", got, want)
	}
	updated := testScorecardGroupMustApply(t, h.Apply(state, plan.Planned, h.Config(cfg), plan.Private))
	if testScorecardGroupAttr(t, updated, "updated_at") == testScorecardGroupAttr(t, state, "updated_at") {
		t.Errorf("updated_at should change after an update")
	}
	h.ExpectEmptyPlan(updated, cfg, nil)

	// A configured map that Port answers with an extra key: the apply fails and names the key; the state holds it.
	extraAPI := newTestScorecardGroupServer(t)
	extraAPI.respond = func(stored map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range stored {
			out[k] = v
		}
		properties := map[string]any{"d": "z"}
		if configured, ok := stored["groupProperties"].(map[string]any); ok {
			for k, v := range configured {
				properties[k] = v
			}
		}
		out["groupProperties"] = properties
		return out
	}
	eh := newTestScorecardGroupHarness(t, extraAPI)
	setting := testScorecardGroupShared("grp")
	setting["group_properties"] = `{"a":1}`
	res := testScorecardGroupMustCreate(t, eh, setting)
	if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, `Port added key "d"`) {
		t.Fatalf("expected an error naming the added key d, got: %s", testScorecardGroupDiagText(res.Diagnostics))
	}
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_properties")), `{"a":1,"d":"z"}`)
}

// V-P12: after an import the state shows every key Port holds. A configuration that sets the
// map owns it whole: the plan shows the dropped key as removed, the PUT sends exactly the configured map (no null) and
// Port clears what the body leaves out. A key another writer adds later is shown by Read and removed by the next apply.
func TestReviewScorecardGroup_ImportOwnership(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	stored := testScorecardGroupStoredShared("grp", []any{testScorecardGroupStoredRule("has-owner", nil, nil)})
	stored["groupProperties"] = map[string]any{"a": 1.0, "b": 2.0}
	api.Put("grp", stored)

	imported := h.ImportByID("grp")
	if testScorecardGroupHasError(imported.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(imported.Diagnostics))
	}
	if imported.Identity != "grp" {
		t.Errorf("import must set the identity, got %q", imported.Identity)
	}
	read := h.Read(imported.State, imported.Private)
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, read.State, "group_properties")), `{"a":1,"b":2}`)
	if strings.Contains(string(read.Private), "scorecard_group_import") {
		t.Errorf("the import marker must be cleared after the first Read: %s", read.Private)
	}

	cfg := testScorecardGroupShared("grp")
	cfg["group_properties"] = `{"a":1}`
	res, plan, writes := testScorecardGroupUpdate(t, h, api, "grp", read.State, cfg, read.Private)
	if plan.Planned.Equal(read.State) {
		t.Fatalf("the plan must show the removal of b")
	}
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, plan.Planned, "group_properties")), `{"a":1}`)
	state := testScorecardGroupMustApply(t, res)
	body := testScorecardGroupOnePut(t, writes)
	testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupProperties"]), `{"a":1}`)
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "group_properties")), `{"a":1}`)
	if keys := api.ServerKeys("grp", "groupProperties"); len(keys) != 1 || keys["a"] == nil {
		t.Errorf("Port must hold only a after the PUT, got %v", keys)
	}

	// Another writer adds c: Read shows it, the plan removes it again, and the apply sends exactly {a:1}.
	api.AddKey("grp", "groupProperties", "c", 3.0)
	after := h.Read(state, nil)
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, after.State, "group_properties")), `{"a":1,"c":3}`)
	res, plan, writes = testScorecardGroupUpdate(t, h, api, "grp", after.State, cfg, nil)
	if plan.Planned.Equal(after.State) {
		t.Fatalf("the plan must show the removal of c")
	}
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, plan.Planned, "group_properties")), `{"a":1}`)
	state = testScorecardGroupMustApply(t, res)
	testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, testScorecardGroupOnePut(t, writes)["groupProperties"]), `{"a":1}`)
	h.ExpectEmptyPlan(state, cfg, nil)
}

// V-P16 (P5, Review F-3): an import whose configuration matches Port gives a Noop plan and no write. A later apply
// that drops a key of a set map and a rule key sends the maps exactly; the scorecard_relations attribute the
// configuration no longer sets is not sent, so Port keeps it, and the state keeps it.
func TestReviewScorecardGroup_ImportNoopThenRemove(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	stored := testScorecardGroupStoredShared("grp", []any{testScorecardGroupStoredRule("has-owner",
		map[string]any{"x": "1", "y": "2"}, nil)})
	stored["groupProperties"] = map[string]any{"a": 1.0, "b": 2.0}
	stored["scorecardRelations"] = map[string]any{"p": []any{"t"}}
	api.Put("grp", stored)

	imported := h.ImportAndRead("grp")
	if testScorecardGroupHasError(imported.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(imported.Diagnostics))
	}

	cfg := testScorecardGroupShared("grp")
	cfg["group_properties"] = `{"a":1,"b":2}`
	cfg["scorecard_relations"] = `{"p":["t"]}`
	cfg["rules"] = []any{testScorecardGroupRuleWith("has-owner", `{"x":"1","y":"2"}`, "")}
	api.Reset()
	h.ExpectEmptyPlan(imported.State, cfg, imported.Private)
	if writes := api.Writes(); len(writes) != 0 {
		t.Fatalf("a Noop plan records no write, got %+v", writes)
	}

	cfg["group_properties"] = `{"a":1}`
	delete(cfg, "scorecard_relations")
	cfg["rules"] = []any{testScorecardGroupRuleWith("has-owner", `{"x":"1"}`, "")}
	res, _, writes := testScorecardGroupUpdate(t, h, api, "grp", imported.State, cfg, imported.Private)
	state := testScorecardGroupMustApply(t, res)
	body := testScorecardGroupOnePut(t, writes)
	testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupProperties"]), `{"a":1}`)
	if _, has := body["scorecardRelations"]; has {
		t.Errorf("scorecard_relations is no longer set: it must not be sent, got %s", writes[0].Body)
	}
	rule := body["rules"].([]any)[0].(map[string]any)
	testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, rule["properties"]), `{"x":"1"}`)

	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "group_properties")), `{"a":1}`)
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "scorecard_relations")), `{"p":["t"]}`)
	testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupFirstRule(t, state)["properties"]), `{"x":"1"}`)
	h.ExpectEmptyPlan(state, cfg, nil)
}

// V-P17 (P5, Review F-7): the ownership rule covers the rule maps, in every shape change.
func TestReviewScorecardGroup_RuleMapKeyRemoval(t *testing.T) {
	put := func(t *testing.T, from, to map[string]any) (map[string]any, *testScorecardGroupHarness, tftypes.Value) {
		t.Helper()
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, from))
		res, _, writes := testScorecardGroupUpdate(t, h, api, "grp", state, to, nil)
		next := testScorecardGroupMustApply(t, res)
		return testScorecardGroupOnePut(t, writes), h, next
	}
	sharedRules := func(rules ...any) map[string]any {
		cfg := testScorecardGroupShared("grp")
		cfg["rules"] = rules
		return cfg
	}
	perBlueprint := func(service, team []any) map[string]any {
		cfg := testScorecardGroupPerBlueprint("grp")
		cfg["scorecards"] = map[string]any{"service": map[string]any{"rules": service}, "team": map[string]any{"rules": team}}
		return cfg
	}
	memberRule := func(body map[string]any, blueprint string) map[string]any {
		members := body["scorecards"].(map[string]any)
		return members[blueprint].(map[string]any)["rules"].([]any)[0].(map[string]any)
	}
	wantMap := func(t *testing.T, rule map[string]any, key, want string) {
		t.Helper()
		got, has := rule[key]
		if !has {
			t.Fatalf("rule has no %s, want %s", key, want)
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, got), want)
	}
	rule := func(properties, relations string) any {
		return testScorecardGroupRuleWith("rule-a", properties, relations)
	}

	t.Run("shared", func(t *testing.T) {
		body, h, state := put(t,
			sharedRules(rule(`{"x":"1","y":"2"}`, `{"r":["t"]}`)),
			sharedRules(rule(`{"x":"1"}`, "")))
		sent := body["rules"].([]any)[0].(map[string]any)
		wantMap(t, sent, "properties", `{"x":"1"}`)
		if _, has := sent["relations"]; has {
			t.Errorf("the rule relations attribute is no longer set: the rule is sent without it, got %v", sent["relations"])
		}
		// Port clears the relations of a rule that is sent without them (jira-TF-59-66): the plan showed the
		// removal and the state follows.
		got := testScorecardGroupFirstRule(t, state)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(got["properties"]), `{"x":"1"}`)
		if got["relations"] != nil {
			t.Errorf("the removed rule relations must leave the state, got %v", got["relations"])
		}
		h.ExpectEmptyPlan(state, sharedRules(rule(`{"x":"1"}`, "")), nil)
	})

	t.Run("per blueprint member", func(t *testing.T) {
		body, _, _ := put(t,
			perBlueprint([]any{rule(`{"x":"1","y":"2"}`, "")}, []any{rule(`{"x":"1","y":"2"}`, "")}),
			perBlueprint([]any{rule(`{"x":"1"}`, "")}, []any{rule(`{"x":"1","y":"2"}`, "")}))
		wantMap(t, memberRule(body, "service"), "properties", `{"x":"1"}`)
		wantMap(t, memberRule(body, "team"), "properties", `{"x":"1","y":"2"}`)
	})

	t.Run("shared to per blueprint", func(t *testing.T) {
		body, _, _ := put(t,
			sharedRules(rule(`{"x":"1","y":"2"}`, "")),
			perBlueprint([]any{rule(`{"x":"1"}`, "")}, []any{rule(`{"x":"1"}`, "")}))
		for _, blueprint := range []string{"service", "team"} {
			wantMap(t, memberRule(body, blueprint), "properties", `{"x":"1"}`)
		}
	})

	t.Run("per blueprint to shared", func(t *testing.T) {
		body, _, _ := put(t,
			perBlueprint([]any{rule(`{"x":"1","y":"2"}`, "")}, []any{rule(`{"x":"1","z":"3"}`, "")}),
			sharedRules(rule(`{"x":"1"}`, "")))
		wantMap(t, body["rules"].([]any)[0].(map[string]any), "properties", `{"x":"1"}`)
	})

	t.Run("new identifier with unset maps sends no map", func(t *testing.T) {
		body, _, _ := put(t,
			sharedRules(rule(`{"x":"1","y":"2"}`, "")),
			sharedRules(testScorecardGroupRuleWith("rule-b", "", "")))
		sent := body["rules"].([]any)[0].(map[string]any)
		if _, has := sent["properties"]; has {
			t.Errorf("a new rule with no properties set must send none, got %v", sent["properties"])
		}
	})

	t.Run("reordering rules sends no request", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		first := sharedRules(testScorecardGroupRuleWith("rule-a", `{"x":"1"}`, ""), testScorecardGroupRuleWith("rule-b", `{"x":"2"}`, ""))
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, first))
		api.Reset()
		h.ExpectEmptyPlan(state, sharedRules(testScorecardGroupRuleWith("rule-b", `{"x":"2"}`, ""), testScorecardGroupRuleWith("rule-a", `{"x":"1"}`, "")), nil)
		if calls := api.Calls(); len(calls) != 0 {
			t.Errorf("reordering rules must send no request, got %+v", calls)
		}
	})
}

// V-P18: a key the plan removes from an owned map that Port still holds after the PUT is never hidden:
// the apply fails at the map attribute naming the key, the state keeps Port's value and the next plan shows the removal
// again. A key Port clears, in any form, raises no error.
func TestReviewScorecardGroup_RemovedKeyKept(t *testing.T) {
	type holder func(group map[string]any)
	keep := func(attribute, key string, value any) holder {
		return func(group map[string]any) {
			current, _ := group[attribute].(map[string]any)
			next := map[string]any{}
			for k, v := range current {
				next[k] = v
			}
			if value == "__omit__" {
				delete(next, key)
			} else {
				next[key] = value
			}
			group[attribute] = next
		}
	}
	setup := func(t *testing.T, respond holder, attribute string) (*testScorecardGroupHarness, map[string]any, testScorecardGroupResult) {
		t.Helper()
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		cfg := testScorecardGroupShared("grp")
		cfg["group_properties"] = `{"a":1,"b":2}`
		cfg["group_relations"] = `{"r":["t"],"s":["t"]}`
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
		api.respond = func(stored map[string]any) map[string]any {
			respond(stored)
			return stored
		}
		next := testScorecardGroupShared("grp")
		next["group_properties"] = `{"a":1,"b":2}`
		next["group_relations"] = `{"r":["t"],"s":["t"]}`
		if attribute == "group_properties" {
			next["group_properties"] = `{"a":1}`
		} else {
			next["group_relations"] = `{"s":["t"]}`
		}
		res, _, _ := testScorecardGroupUpdate(t, h, api, "grp", state, next, nil)
		return h, next, res
	}
	errorAt := func(res testScorecardGroupResult, attribute, sentence string) bool {
		for _, d := range res.Diagnostics {
			if d.Attribute != nil && d.Attribute.String() == `AttributeName("`+attribute+`")` &&
				d.Summary == "Port stored a different scorecard group configuration" && strings.Contains(d.Detail, sentence) {
				return true
			}
		}
		return false
	}

	t.Run("kept key fails the apply and stays in the state", func(t *testing.T) {
		h, next, res := setup(t, keep("groupProperties", "b", 2.0), "group_properties")
		if !errorAt(res, "group_properties", `Port kept key "b"`) {
			t.Fatalf("expected an error at group_properties containing Port kept key \"b\": %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_properties")), `{"a":1,"b":2}`)
		plan := h.Plan(res.State, h.Config(next), nil)
		if testScorecardGroupHasError(plan.Diagnostics) {
			t.Fatal(testScorecardGroupDiagText(plan.Diagnostics))
		}
		if plan.Planned.Equal(res.State) {
			t.Error("the next plan must show the removal of b again")
		}
	})

	for name, respond := range map[string]holder{
		"b null":    keep("groupProperties", "b", nil),
		"b empty":   keep("groupProperties", "b", []any{}),
		"b omitted": keep("groupProperties", "b", "__omit__"),
	} {
		t.Run("cleared as "+name, func(t *testing.T) {
			_, _, res := setup(t, respond, "group_properties")
			if testScorecardGroupHasError(res.Diagnostics) {
				t.Fatal(testScorecardGroupDiagText(res.Diagnostics))
			}
			testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_properties")), `{"a":1}`)
		})
	}

	t.Run("relation returned as an empty list is cleared", func(t *testing.T) {
		_, _, res := setup(t, keep("groupRelations", "r", []any{}), "group_relations")
		if testScorecardGroupHasError(res.Diagnostics) {
			t.Fatal(testScorecardGroupDiagText(res.Diagnostics))
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_relations")), `{"s":["t"]}`)
	})

	t.Run("relation kept fails the apply", func(t *testing.T) {
		_, _, res := setup(t, keep("groupRelations", "r", []any{"t"}), "group_relations")
		if !errorAt(res, "group_relations", `Port kept key "r"`) {
			t.Fatalf("expected an error at group_relations containing Port kept key \"r\": %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_relations")), `{"r":["t"],"s":["t"]}`)
	})

	t.Run("rule map", func(t *testing.T) {
		for name, held := range map[string]bool{"kept": true, "cleared": false} {
			t.Run(name, func(t *testing.T) {
				api := newTestScorecardGroupServer(t)
				h := newTestScorecardGroupHarness(t, api)
				cfg := testScorecardGroupShared("grp")
				cfg["rules"] = []any{testScorecardGroupRuleWith("has-owner", `{"x":"1","y":"2"}`, "")}
				state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
				api.respond = func(stored map[string]any) map[string]any {
					out := testScorecardGroupClone(stored).(map[string]any)
					rule := out["rules"].([]any)[0].(map[string]any)
					properties, _ := rule["properties"].(map[string]any)
					if properties == nil {
						properties = map[string]any{}
					}
					delete(properties, "y")
					if held {
						properties["y"] = "2"
					}
					rule["properties"] = properties
					return out
				}
				cfg["rules"] = []any{testScorecardGroupRuleWith("has-owner", `{"x":"1"}`, "")}
				res, _, _ := testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
				if !held {
					if testScorecardGroupHasError(res.Diagnostics) {
						t.Fatal(testScorecardGroupDiagText(res.Diagnostics))
					}
					testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupFirstRule(t, res.State)["properties"]), `{"x":"1"}`)
					return
				}
				found := false
				for _, d := range res.Diagnostics {
					if d.Attribute != nil && d.Attribute.String() == `AttributeName("rules")` &&
						strings.Contains(d.Detail, "has-owner") && strings.Contains(d.Detail, `Port kept key "y"`) {
						found = true
					}
				}
				if !found {
					t.Errorf("expected an error at rules naming the rule and Port kept key \"y\": %s", testScorecardGroupDiagText(res.Diagnostics))
				}
				testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupFirstRule(t, res.State)["properties"]), `{"x":"1","y":"2"}`)
				plan := h.Plan(res.State, h.Config(cfg), nil)
				if plan.Planned.Equal(res.State) {
					t.Error("the next plan must show the removal of y again")
				}
			})
		}
	})
}

// V-P19 (P5, SoW Rev3 A15, A17, Review F-9, F-11): import stores every key Port holds (`$team`, an out-of-band key, a
// rule key, a scorecard property). A map the configuration sets is owned whole: the plan shows each key it omits as
// removed and the apply sends exactly the configured map, no null. A map the configuration does not set is left as Port
// holds it.
func TestReviewScorecardGroup_ImportUnconfiguredKeys(t *testing.T) {
	storedGroup := func() map[string]any {
		stored := testScorecardGroupStoredShared("grp", []any{testScorecardGroupStoredRule("has-owner",
			map[string]any{"x": "1", "oob": "2"}, nil)})
		stored["groupRelations"] = map[string]any{"$team": []any{"platform"}, "owner": []any{"u1"}}
		stored["groupProperties"] = map[string]any{"a": 1.0, "ext": "x"}
		stored["scorecardProperties"] = map[string]any{"sp": "keep"}
		return stored
	}
	imported := func(t *testing.T) (*testScorecardGroupServer, *testScorecardGroupHarness, testScorecardGroupResult) {
		t.Helper()
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		api.Put("grp", storedGroup())
		res := h.ImportAndRead("grp")
		if testScorecardGroupHasError(res.Diagnostics) {
			t.Fatal(testScorecardGroupDiagText(res.Diagnostics))
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_relations")), `{"$team":["platform"],"owner":["u1"]}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_properties")), `{"a":1,"ext":"x"}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "scorecard_properties")), `{"sp":"keep"}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupFirstRule(t, res.State)["properties"]), `{"x":"1","oob":"2"}`)
		return api, h, res
	}
	omitting := func() map[string]any {
		cfg := testScorecardGroupShared("grp")
		cfg["group_relations"] = `{"owner":["u1"]}`
		cfg["group_properties"] = `{"a":1}`
		cfg["rules"] = []any{testScorecardGroupRuleWith("has-owner", `{"x":"1"}`, "")}
		return cfg
	}
	everything := func() map[string]any {
		cfg := testScorecardGroupShared("grp")
		cfg["group_relations"] = `{"$team":["platform"],"owner":["u1"]}`
		cfg["group_properties"] = `{"a":1,"ext":"x"}`
		cfg["rules"] = []any{testScorecardGroupRuleWith("has-owner", `{"oob":"2","x":"1"}`, "")}
		return cfg
	}
	countNulls := func(v any) int {
		var walk func(v any) int
		walk = func(v any) int {
			switch x := v.(type) {
			case nil:
				return 1
			case map[string]any:
				n := 0
				for _, e := range x {
					n += walk(e)
				}
				return n
			case []any:
				n := 0
				for _, e := range x {
					n += walk(e)
				}
				return n
			}
			return 0
		}
		return walk(v)
	}

	t.Run("a omitted keys are shown removed and the set maps are sent as configured", func(t *testing.T) {
		api, h, imp := imported(t)
		cfg := omitting()
		res, plan, writes := testScorecardGroupUpdate(t, h, api, "grp", imp.State, cfg, imp.Private)
		if plan.Planned.Equal(imp.State) {
			t.Fatal("the plan must show the removal of the omitted keys, never a Noop with a hidden removal")
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, plan.Planned, "group_relations")), `{"owner":["u1"]}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, plan.Planned, "scorecard_properties")),
			testScorecardGroupAsText(testScorecardGroupAttr(t, imp.State, "scorecard_properties")))
		state := testScorecardGroupMustApply(t, res)
		body := testScorecardGroupOnePut(t, writes)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupRelations"]), `{"owner":["u1"]}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupProperties"]), `{"a":1}`)
		rule := body["rules"].([]any)[0].(map[string]any)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, rule["properties"]), `{"x":"1"}`)
		if _, has := body["scorecardProperties"]; has {
			t.Errorf("scorecard_properties is not set: it must not be sent, got %s", writes[0].Body)
		}
		if n := countNulls(body); n != 0 {
			t.Errorf("no map may carry a null, got %d nulls in %s", n, writes[0].Body)
		}
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "group_relations")), `{"owner":["u1"]}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "group_properties")), `{"a":1}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupFirstRule(t, state)["properties"]), `{"x":"1"}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupAsText(testScorecardGroupAttr(t, state, "scorecard_properties")), `{"sp":"keep"}`)
		h.ExpectEmptyPlan(state, cfg, nil)
	})

	t.Run("b configuring every imported key plans nothing and sends nothing", func(t *testing.T) {
		api, h, imp := imported(t)
		api.Reset()
		h.ExpectEmptyPlan(imp.State, everything(), imp.Private)
		if writes := api.Writes(); len(writes) != 0 {
			t.Fatalf("a Noop plan records no write, got %+v", writes)
		}
	})

	t.Run("c configuring every imported key then another change sends them as configured", func(t *testing.T) {
		api, h, imp := imported(t)
		cfg := everything()
		cfg["title"] = "Renamed"
		res, _, writes := testScorecardGroupUpdate(t, h, api, "grp", imp.State, cfg, imp.Private)
		testScorecardGroupMustApply(t, res)
		body := testScorecardGroupOnePut(t, writes)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupRelations"]), `{"$team":["platform"],"owner":["u1"]}`)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupProperties"]), `{"a":1,"ext":"x"}`)
		rule := body["rules"].([]any)[0].(map[string]any)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, rule["properties"]), `{"x":"1","oob":"2"}`)
		if _, has := body["scorecardProperties"]; has {
			t.Errorf("scorecard_properties is not set: it must not be sent, got %s", writes[0].Body)
		}
		if n := countNulls(body); n != 0 {
			t.Errorf("no key may be null, got %d nulls in %s", n, writes[0].Body)
		}
	})

	t.Run("d a key Port keeps although the plan removes it fails the apply and names it", func(t *testing.T) {
		api, h, imp := imported(t)
		api.respond = func(stored map[string]any) map[string]any {
			relations, _ := stored["groupRelations"].(map[string]any)
			next := map[string]any{}
			for k, v := range relations {
				next[k] = v
			}
			next["$team"] = []any{"platform"}
			stored["groupRelations"] = next
			return stored
		}
		cfg := omitting()
		res, _, _ := testScorecardGroupUpdate(t, h, api, "grp", imp.State, cfg, imp.Private)
		if !testScorecardGroupHasError(res.Diagnostics) {
			t.Fatal("Port kept $team: the apply must fail")
		}
		found := false
		for _, d := range res.Diagnostics {
			if d.Attribute != nil && d.Attribute.String() == `AttributeName("group_relations")` && strings.Contains(d.Detail, `Port kept key "$team"`) {
				found = true
			}
		}
		if !found {
			t.Errorf("expected an error at group_relations containing Port kept key \"$team\": %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		if got := testScorecardGroupAsText(testScorecardGroupAttr(t, res.State, "group_relations")); !strings.Contains(got, "$team") {
			t.Errorf("the state must keep Port's $team, got %s", got)
		}
		plan := h.Plan(res.State, h.Config(cfg), nil)
		if plan.Planned.Equal(res.State) {
			t.Error("the next plan must show the removal again")
		}
	})

	t.Run("e the top-level map attributes are Optional and Computed, with no default and no plan modifier; a rule's maps are Optional only; the data source is Computed", func(t *testing.T) {
		names := []string{"group_properties", "scorecard_properties", "group_relations", "scorecard_relations"}
		attrs := scorecardGroupResourceSchema().Attributes
		for _, name := range names {
			a, ok := attrs[name].(schema.StringAttribute)
			if !ok || !a.IsOptional() || !a.IsComputed() || a.Default != nil || len(a.PlanModifiers) != 0 {
				t.Errorf("%s must be Optional and Computed with no Default and no plan modifier", name)
			}
		}
		rules, ok := attrs["rules"].(schema.SetNestedAttribute)
		if !ok {
			t.Fatal("rules must be a set nested attribute")
		}
		for _, name := range []string{"properties", "relations"} {
			a, ok := rules.NestedObject.Attributes[name].(schema.StringAttribute)
			// Port clears a rule map that an update leaves out (jira-TF-59-66, G5.b (e)): a rule's maps are always
			// owned, so they are not computed.
			if !ok || !a.IsOptional() || a.IsComputed() || a.Default != nil || len(a.PlanModifiers) != 0 {
				t.Errorf("rules[].%s must be Optional only with no Default and no plan modifier", name)
			}
		}
		data := scorecardGroupDataSourceSchema().Attributes
		for _, name := range names {
			if a := data[name]; a == nil || !a.IsComputed() || a.IsOptional() || a.IsRequired() {
				t.Errorf("data source %s must be Computed only", name)
			}
		}
		dataRules, ok := data["rules"].(dschema.SetNestedAttribute)
		if !ok {
			t.Fatal("data source rules must be a set nested attribute")
		}
		for _, name := range []string{"properties", "relations"} {
			if a := dataRules.NestedObject.Attributes[name]; a == nil || !a.IsComputed() || a.IsOptional() {
				t.Errorf("data source rules[].%s must be Computed only", name)
			}
		}
	})
}

// V-P20: a map the configuration sets is owned whole. A key Port holds in it that
// the configuration does not set is shown by Read, is in the plan as removed (also when another attribute changes)
// and is removed by the apply, whose PUT carries exactly the configured map. Every PUT is checked against the V-P20
// invariant. Variant: the configuration adds the key with Port's value and the plan is a Noop.
func TestReviewScorecardGroup_OutOfBandKeyInOwnedMap(t *testing.T) {
	topLevel := func(attribute string) func(m string) map[string]any {
		return func(m string) map[string]any {
			cfg := testScorecardGroupShared("grp")
			cfg[attribute] = m
			return cfg
		}
	}
	type mapCase struct {
		name       string
		value, oob string
		cfg        func(m string) map[string]any
		add        func(api *testScorecardGroupServer)
		read       func(t *testing.T, state tftypes.Value) string
		sent       func(body map[string]any) any
	}
	topRead := func(attribute string) func(t *testing.T, state tftypes.Value) string {
		return func(t *testing.T, state tftypes.Value) string {
			t.Helper()
			return testScorecardGroupAsText(testScorecardGroupAttr(t, state, attribute))
		}
	}
	topAdd := func(key string, value any) func(api *testScorecardGroupServer) {
		return func(api *testScorecardGroupServer) { api.AddKey("grp", key, "oob", value) }
	}
	topSent := func(key string) func(body map[string]any) any {
		return func(body map[string]any) any { return body[key] }
	}
	props, rels := `{"k":"v"}`, `{"k":["t"]}`
	cases := []mapCase{
		{name: "group_properties", value: props, oob: `{"k":"v","oob":"z"}`, cfg: topLevel("group_properties"),
			add: topAdd("groupProperties", "z"), read: topRead("group_properties"), sent: topSent("groupProperties")},
		{name: "scorecard_properties", value: props, oob: `{"k":"v","oob":"z"}`, cfg: topLevel("scorecard_properties"),
			add: topAdd("scorecardProperties", "z"), read: topRead("scorecard_properties"), sent: topSent("scorecardProperties")},
		{name: "group_relations", value: rels, oob: `{"k":["t"],"oob":["u"]}`, cfg: topLevel("group_relations"),
			add: topAdd("groupRelations", []any{"u"}), read: topRead("group_relations"), sent: topSent("groupRelations")},
		{name: "scorecard_relations", value: rels, oob: `{"k":["t"],"oob":["u"]}`, cfg: topLevel("scorecard_relations"),
			add: topAdd("scorecardRelations", []any{"u"}), read: topRead("scorecard_relations"), sent: topSent("scorecardRelations")},
		{name: "shared rule properties", value: props, oob: `{"k":"v","oob":"z"}`,
			cfg: func(m string) map[string]any {
				cfg := testScorecardGroupShared("grp")
				cfg["rules"] = []any{testScorecardGroupRuleWith("rule-a", m, "")}
				return cfg
			},
			add: func(api *testScorecardGroupServer) { api.AddRuleKey("grp", "", "rule-a", "properties", "oob", "z") },
			read: func(t *testing.T, state tftypes.Value) string {
				t.Helper()
				return testScorecardGroupAsText(testScorecardGroupFirstRule(t, state)["properties"])
			},
			sent: func(body map[string]any) any { return body["rules"].([]any)[0].(map[string]any)["properties"] }},
		{name: "per-blueprint member rule relations", value: rels, oob: `{"k":["t"],"oob":["u"]}`,
			cfg: func(m string) map[string]any {
				cfg := testScorecardGroupPerBlueprint("grp")
				cfg["scorecards"] = map[string]any{
					"service": map[string]any{"rules": []any{testScorecardGroupRuleWith("rule-a", "", m)}},
					"team":    map[string]any{"rules": []any{testScorecardGroupRuleWith("rule-b", "", "")}},
				}
				return cfg
			},
			add: func(api *testScorecardGroupServer) {
				api.AddRuleKey("grp", "service", "rule-a", "relations", "oob", []any{"u"})
			},
			read: func(t *testing.T, state tftypes.Value) string {
				t.Helper()
				return testScorecardGroupAsText(testScorecardGroupMemberRule(t, state, "service", "rule-a")["relations"])
			},
			sent: func(body map[string]any) any {
				return body["scorecards"].(map[string]any)["service"].(map[string]any)["rules"].([]any)[0].(map[string]any)["relations"]
			}},
	}

	for _, c := range cases {
		setup := func(t *testing.T) (*testScorecardGroupServer, *testScorecardGroupHarness, testScorecardGroupResult) {
			t.Helper()
			api := newTestScorecardGroupServer(t)
			h := newTestScorecardGroupHarness(t, api)
			state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, c.cfg(c.value)))
			testScorecardGroupJSONEqual(t, c.read(t, state), c.value)
			c.add(api)
			read := h.Read(state, nil)
			testScorecardGroupJSONEqual(t, c.read(t, read.State), c.oob)
			return api, h, read
		}
		for _, title := range []bool{false, true} {
			name := c.name + " plain"
			if title {
				name = c.name + " with a title change"
			}
			t.Run(name, func(t *testing.T) {
				api, h, read := setup(t)
				cfg := c.cfg(c.value)
				if title {
					cfg["title"] = "Renamed"
				}
				res, plan, writes := testScorecardGroupUpdate(t, h, api, "grp", read.State, cfg, nil)
				if testScorecardGroupHasError(plan.Diagnostics) {
					t.Fatal(testScorecardGroupDiagText(plan.Diagnostics))
				}
				if plan.Planned.Equal(read.State) {
					t.Fatal("the plan must show the removal of oob")
				}
				testScorecardGroupJSONEqual(t, c.read(t, plan.Planned), c.value)
				state := testScorecardGroupMustApply(t, res)
				body := testScorecardGroupOnePut(t, writes)
				testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, c.sent(body)), c.value)
				testScorecardGroupJSONEqual(t, c.read(t, state), c.value)
				h.ExpectEmptyPlan(state, cfg, nil)
			})
		}
		t.Run(c.name+" configured with Port's value is a Noop", func(t *testing.T) {
			api, h, read := setup(t)
			api.Reset()
			h.ExpectEmptyPlan(read.State, c.cfg(c.oob), nil)
			if writes := api.Writes(); len(writes) != 0 {
				t.Fatalf("a Noop plan records no write, got %+v", writes)
			}
		})
	}
}

// V-P21: a top-level map the configuration does not set is not owned: Terraform
// never sends it, the state mirrors Port's keys, they never cause a plan change, and a PUT that clears an unsent map
// is reported naming the key (the tripwire). A rule's maps are the exception (G5.b (e), live run jira-TF-59-66: Port
// clears a rule map that an update leaves out): they are always owned, so an unset rule map is shown removed.
func TestReviewScorecardGroup_UnsetMapNotOwned(t *testing.T) {
	cfgFor := func() map[string]any {
		cfg := testScorecardGroupShared("grp")
		cfg["rules"] = []any{testScorecardGroupRuleWith("rule-a", "", "")}
		return cfg
	}
	holdOutOfBand := func(api *testScorecardGroupServer) {
		api.AddKey("grp", "groupProperties", "ext", "x")
		api.AddKey("grp", "groupRelations", "$team", []any{"t"})
	}
	text := func(v any) string { return testScorecardGroupAsText(v) }

	t.Run("mirror, no plan, title change keeps them", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		inject := true
		api.respond = func(stored map[string]any) map[string]any {
			out := testScorecardGroupClone(stored).(map[string]any)
			if inject {
				out["groupProperties"] = map[string]any{"ext": "x"}
				out["groupRelations"] = map[string]any{"$team": []any{"t"}}
			}
			return out
		}
		h := newTestScorecardGroupHarness(t, api)
		cfg := cfgFor()
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, state, "group_properties")), `{"ext":"x"}`)
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, state, "group_relations")), `{"$team":["t"]}`)
		inject = false
		holdOutOfBand(api)
		read := h.Read(state, nil)
		if !read.State.Equal(state) {
			t.Errorf("Read changed the state:\n%s\n%s", read.State, state)
		}
		h.ExpectEmptyPlan(state, cfg, nil)

		cfg["title"] = "Renamed"
		res, _, writes := testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
		next := testScorecardGroupMustApply(t, res)
		body := testScorecardGroupOnePut(t, writes)
		for _, key := range []string{"groupProperties", "groupRelations"} {
			if _, has := body[key]; has {
				t.Errorf("%s is not set: it must not be sent, got %s", key, writes[0].Body)
			}
		}
		if keys := api.ServerKeys("grp", "groupProperties"); keys["ext"] == nil {
			t.Errorf("Port must keep ext, got %v", keys)
		}
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, next, "group_properties")), `{"ext":"x"}`)
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, next, "group_relations")), `{"$team":["t"]}`)
		h.ExpectEmptyPlan(next, cfg, nil)
	})

	t.Run("a rule's maps are owned although the configuration does not set them", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		cfg := cfgFor()
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
		api.AddRuleKey("grp", "", "rule-a", "properties", "d", "1")
		state = h.Read(state, nil).State
		testScorecardGroupJSONEqual(t, text(testScorecardGroupFirstRule(t, state)["properties"]), `{"d":"1"}`)

		// The plan shows the key removed, because the rule sets no properties; the apply sends the rule without
		// them and Port clears them.
		res, plan, writes := testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
		if plan.Planned.Equal(state) {
			t.Fatal("the plan must show the removal of the rule property d")
		}
		next := testScorecardGroupMustApply(t, res)
		if _, has := testScorecardGroupOnePut(t, writes)["rules"].([]any)[0].(map[string]any)["properties"]; has {
			t.Errorf("the rule sets no properties: it is sent without them, got %s", writes[0].Body)
		}
		if got := testScorecardGroupFirstRule(t, next)["properties"]; got != nil {
			t.Errorf("the state must not hold the cleared rule property, got %v", got)
		}
		h.ExpectEmptyPlan(next, cfg, nil)
	})

	t.Run("O3 set, unset and clear a map", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		cfg := cfgFor()
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
		holdOutOfBand(api)
		state = h.Read(state, nil).State

		// (i) the configuration sets group_properties: the map is owned whole and ext is shown removed.
		cfg["group_properties"] = `{"a":1}`
		res, plan, writes := testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, plan.Planned, "group_properties")), `{"a":1}`)
		state = testScorecardGroupMustApply(t, res)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, testScorecardGroupOnePut(t, writes)["groupProperties"]), `{"a":1}`)
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, state, "group_properties")), `{"a":1}`)

		// (ii) the attribute is removed: nothing to do, the state keeps {a:1}, and a title change does not send it.
		delete(cfg, "group_properties")
		api.Reset()
		h.ExpectEmptyPlan(state, cfg, nil)
		if writes := api.Writes(); len(writes) != 0 {
			t.Fatalf("removing a map from the configuration is a Noop, got %+v", writes)
		}
		cfg["title"] = "Renamed"
		res, _, writes = testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
		state = testScorecardGroupMustApply(t, res)
		if _, has := testScorecardGroupOnePut(t, writes)["groupProperties"]; has {
			t.Errorf("group_properties is not set: it must not be sent, got %s", writes[0].Body)
		}
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, state, "group_properties")), `{"a":1}`)

		// (iii) {} clears the map.
		cfg["group_properties"] = "{}"
		res, _, writes = testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
		state = testScorecardGroupMustApply(t, res)
		testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, testScorecardGroupOnePut(t, writes)["groupProperties"]), "{}")
		testScorecardGroupJSONEqual(t, text(testScorecardGroupAttr(t, state, "group_properties")), "{}")
		h.ExpectEmptyPlan(state, cfg, nil)
	})

	tripwire := func(t *testing.T, attribute, key string) {
		t.Helper()
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		cfg := cfgFor()
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
		holdOutOfBand(api)
		state = h.Read(state, nil).State
		api.clearOmittedMaps = true
		cfg["title"] = "Renamed"
		res, _, _ := testScorecardGroupUpdate(t, h, api, "grp", state, cfg, nil)
		found := false
		for _, d := range res.Diagnostics {
			if d.Attribute != nil && d.Attribute.String() == `AttributeName("`+attribute+`")` &&
				strings.Contains(d.Detail, `Port removed key "`+key+`"`) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected an error at %s containing Port removed key %q: %s", attribute, key, testScorecardGroupDiagText(res.Diagnostics))
		}
		if got := text(testScorecardGroupAttr(t, res.State, attribute)); strings.Contains(got, key) {
			t.Errorf("the state must be the projection of Port's answer, got %s", got)
		}
	}
	t.Run("tripwire: a PUT that clears the top-level maps", func(t *testing.T) { tripwire(t, "group_properties", "ext") })
}

// V-H1 self-test: the harness models core's proposed new state. An unset top-level map takes the prior value; a
// set map takes the configuration; a rule's properties and relations are Optional only, so an unset one is null
// whether or not the rule is unchanged.
func TestScorecardGroupHarness_ProposedNew(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	cfg["group_properties"] = `{"a":1}`
	cfg["group_relations"] = `{"r":["t"]}`
	cfg["rules"] = []any{testScorecardGroupRuleWith("rule-a", `{"x":"1"}`, "")}
	prior := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))

	next := testScorecardGroupShared("grp")
	next["group_relations"] = `{"r":["u"]}`
	next["rules"] = []any{testScorecardGroupRuleWith("rule-a", "", "")}
	proposed := h.proposed(prior, h.Config(next))
	if got := testScorecardGroupAsText(testScorecardGroupAttr(t, proposed, "group_properties")); got != testScorecardGroupAsText(testScorecardGroupAttr(t, prior, "group_properties")) || got == "" {
		t.Errorf("an unset top-level map must take the prior value, got %q", got)
	}
	if got := testScorecardGroupAsText(testScorecardGroupAttr(t, proposed, "group_relations")); got != `{"r":["u"]}` {
		t.Errorf("a set map must take the configuration, got %q", got)
	}
	if got := testScorecardGroupFirstRule(t, proposed)["properties"]; got != nil {
		t.Errorf("a rule's properties are Optional only: an unset one is null even in an unchanged rule, got %v", got)
	}

	// A create has no prior: nothing is carried over.
	if got := testScorecardGroupAttr(t, h.proposed(h.Null(), h.Config(testScorecardGroupShared("grp"))), "group_properties"); got != nil {
		t.Errorf("a create proposes null for an unset map, got %v", got)
	}
}

// V-U18: the descriptions say what the ownership rule does, and nothing says the maps are never sent
// or never stored.
func TestScorecardGroupDescriptions_MapOwnership(t *testing.T) {
	resource := scorecardGroupResourceSchema()
	for _, sentence := range []string{
		"is owned whole", "Port replaces the whole map on every update",
		"is shown in the plan as removed and is removed when you apply", "Set a map to `{}` to clear it",
		"between the plan and the apply is replaced by the apply", "A map you do not set is left as Port holds it",
		"stops managing it and does not clear it in Port", "`$team`",
		"The exception is a rule's `properties` and `relations`", "Port clears a rule map that an update leaves out",
	} {
		if !strings.Contains(resource.Description, sentence) {
			t.Errorf("the resource description must contain %q", sentence)
		}
	}
	attrs := resource.Attributes
	rules, _ := attrs["rules"].(schema.SetNestedAttribute)
	descriptions := []string{resource.Description, resource.MarkdownDescription}
	for _, name := range []string{"group_properties", "scorecard_properties", "group_relations", "scorecard_relations"} {
		description := attrs[name].GetDescription()
		for _, sentence := range []string{"is owned whole", "left as Port holds it"} {
			if !strings.Contains(description, sentence) {
				t.Errorf("the description of %s must contain %q", name, sentence)
			}
		}
		descriptions = append(descriptions, description)
	}
	for _, name := range []string{"properties", "relations"} {
		description := rules.NestedObject.Attributes[name].GetDescription()
		for _, sentence := range []string{"is always owned whole", "leaving the map out removes every key it holds"} {
			if !strings.Contains(description, sentence) {
				t.Errorf("the description of rules[].%s must contain %q", name, sentence)
			}
		}
		descriptions = append(descriptions, description)
	}
	data := scorecardGroupDataSourceSchema()
	descriptions = append(descriptions, data.Description, data.MarkdownDescription)
	for _, a := range data.Attributes {
		descriptions = append(descriptions, a.GetDescription())
	}
	for _, path := range []string{"../../../docs/resources/scorecard_group.md", "../../../docs/data-sources/scorecard_group.md"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		descriptions = append(descriptions, string(raw))
	}
	for _, text := range descriptions {
		for _, banned := range []string{"never sent and never stored", "is never sent", "clears every key it held"} {
			if strings.Contains(text, banned) {
				t.Errorf("a description must not say %q: %.200s", banned, text)
			}
		}
	}
}
