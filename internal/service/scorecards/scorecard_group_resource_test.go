// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestScorecardGroupResource_NotFoundIdentity(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))
	api.Delete("grp")

	read := h.Read(state, nil)
	if testScorecardGroupHasError(read.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(read.Diagnostics))
	}
	if !read.State.IsNull() {
		t.Errorf("the state must be removed, got %s", read.State)
	}
	if read.Identity != "grp" {
		t.Errorf("the response identity must equal the prior identity, got %q", read.Identity)
	}
	warned := false
	for _, d := range read.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityWarning && strings.Contains(d.Summary+d.Detail, `"grp"`) {
			warned = true
		}
	}
	if !warned {
		t.Errorf("the warning must name the group: %s", testScorecardGroupDiagText(read.Diagnostics))
	}
}

func TestScorecardGroupResource_ImportState(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)

	byID := h.ImportByID("a/b:c")
	if testScorecardGroupHasError(byID.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(byID.Diagnostics))
	}
	if got := testScorecardGroupAttr(t, byID.State, "identifier"); got != "a/b:c" {
		t.Errorf("identifier = %v, want a/b:c", got)
	}
	if byID.Identity != "a/b:c" {
		t.Errorf("identity = %q, want a/b:c", byID.Identity)
	}
	var private map[string]json.RawMessage
	if err := json.Unmarshal(byID.Private, &private); err != nil {
		t.Fatalf("the private data is not JSON: %v (%s)", err, byID.Private)
	}
	if _, has := private[scorecardGroupPrivateImportKey]; !has {
		t.Errorf("the private import key is missing: %s", byID.Private)
	}
	if len(api.Calls()) != 0 {
		t.Errorf("ImportState must not call the API: %+v", api.Calls())
	}

	byIdentity := h.ImportByIdentity("a/b:c")
	if testScorecardGroupHasError(byIdentity.Diagnostics) || testScorecardGroupAttr(t, byIdentity.State, "identifier") != "a/b:c" {
		t.Errorf("import by identity failed: %s", testScorecardGroupDiagText(byIdentity.Diagnostics))
	}

	// The identity wins over the ID when both are present.
	both, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_scorecard_group", ID: "other", Identity: h.identityValue("a/b:c"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if testScorecardGroupHasError(both.Diagnostics) || len(both.ImportedResources) != 1 {
		t.Fatalf("import with ID and identity failed: %s", testScorecardGroupDiagText(both.Diagnostics))
	}
	if got := testScorecardGroupAttr(t, h.decode(h.resourceType, both.ImportedResources[0].State), "identifier"); got != "a/b:c" {
		t.Errorf("the identity must win, got identifier %v", got)
	}

	for _, id := range []string{"..", ".", "", "a b"} {
		res := h.ImportByID(id)
		if !testScorecardGroupHasError(res.Diagnostics) {
			t.Errorf("import ID %q must be rejected", id)
			continue
		}
		if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "scorecard group identifier") {
			t.Errorf("the error for %q must name the expected format: %s", id, testScorecardGroupDiagText(res.Diagnostics))
		}
	}
}

func TestScorecardGroupModifyPlan(t *testing.T) {
	warning := func(diags []*tfprotov6.Diagnostic, substring string) bool {
		return testScorecardGroupDiagsContain(diags, tfprotov6.DiagnosticSeverityWarning, substring)
	}

	t.Run("convert_from_scorecard", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		cfg := testScorecardGroupShared("grp")
		cfg["convert_from_scorecard"] = "source"
		created, createPlan := h.CreateOrUpdate(h.Null(), cfg, nil)
		state := testScorecardGroupMustApply(t, created)
		if warning(createPlan.Diagnostics, "create only") {
			t.Errorf("a create plan must not warn: %s", testScorecardGroupDiagText(createPlan.Diagnostics))
		}

		changed := testScorecardGroupShared("grp")
		changed["convert_from_scorecard"] = "another"
		for name, next := range map[string]map[string]any{"changed": changed, "removed": testScorecardGroupShared("grp")} {
			plan := h.Plan(state, h.Config(next), nil)
			if testScorecardGroupHasError(plan.Diagnostics) {
				t.Fatalf("%s: %s", name, testScorecardGroupDiagText(plan.Diagnostics))
			}
			if !warning(plan.Diagnostics, "create only") {
				t.Errorf("%s: expected the create-only warning, got %s", name, testScorecardGroupDiagText(plan.Diagnostics))
			}
			if len(plan.RequiresReplace) != 0 {
				t.Errorf("%s: the plan must be an Update, got RequiresReplace %v", name, plan.RequiresReplace)
			}
			if plan.Planned.Equal(state) {
				t.Errorf("%s: the stored value changes, so the plan must not be empty", name)
			}
		}

		same := h.Plan(state, h.Config(cfg), nil)
		if warning(same.Diagnostics, "create only") {
			t.Errorf("an unchanged value must not warn: %s", testScorecardGroupDiagText(same.Diagnostics))
		}
	})

	t.Run("shrinking to one blueprint", func(t *testing.T) {
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))

		shrunk := testScorecardGroupShared("grp")
		shrunk["blueprints"] = []any{"service"}
		plan := h.Plan(state, h.Config(shrunk), nil)
		if !warning(plan.Diagnostics, "disband") {
			t.Errorf("expected the disband warning, got %s", testScorecardGroupDiagText(plan.Diagnostics))
		}
		if len(plan.RequiresReplace) != 0 {
			t.Errorf("shrinking must be an Update, got %v", plan.RequiresReplace)
		}

		unchanged := h.Plan(state, h.Config(testScorecardGroupShared("grp")), nil)
		if warning(unchanged.Diagnostics, "disband") {
			t.Errorf("an unchanged plan must not warn")
		}
		if len(api.Writes()) != 1 {
			t.Errorf("planning must not write: %+v", api.Writes())
		}
	})

	t.Run("create plan", func(t *testing.T) {
		h := newTestScorecardGroupHarness(t, newTestScorecardGroupServer(t))
		plan := h.Plan(h.Null(), h.Config(testScorecardGroupShared("grp")), nil)
		if testScorecardGroupHasError(plan.Diagnostics) || len(plan.Diagnostics) != 0 {
			t.Errorf("a create plan has no diagnostics, got %s", testScorecardGroupDiagText(plan.Diagnostics))
		}
	})
}

func TestScorecardGroupResource_CreateReadBack(t *testing.T) {
	prevTimeout, prevBackoff := scorecardGroupPropagationTimeout, scorecardGroupReadBackoff
	t.Cleanup(func() { scorecardGroupPropagationTimeout, scorecardGroupReadBackoff = prevTimeout, prevBackoff })
	scorecardGroupReadBackoff = time.Millisecond

	groupGET := func(c testScorecardGroupCall) bool {
		return c.Method == http.MethodGet && strings.HasPrefix(c.Path, "/v1/scorecard-groups/")
	}

	t.Run("unusable POST body then 404, 404, 200", func(t *testing.T) {
		scorecardGroupPropagationTimeout = 5 * time.Second
		api := newTestScorecardGroupServer(t)
		var gets atomic.Int32
		api.override = func(c testScorecardGroupCall) (int, any, bool) {
			switch {
			case c.Method == http.MethodPost:
				var group map[string]any
				_ = json.Unmarshal(c.Body, &group)
				group["createdAt"], group["createdBy"] = "2026-01-01T00:00:00.000Z", "user@example.com"
				group["updatedAt"], group["updatedBy"] = "2026-01-01T00:00:00.000Z", "user@example.com"
				api.Put("grp", group)
				return http.StatusOK, map[string]any{"ok": true}, true
			case groupGET(c):
				if gets.Add(1) <= 2 {
					return http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "not yet"}, true
				}
			}
			return 0, nil, false
		}
		h := newTestScorecardGroupHarness(t, api)
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))
		if state.IsNull() {
			t.Fatal("no state was set")
		}
		if got := api.Count(http.MethodGet, "/v1/scorecard-groups/grp"); got != 3 {
			t.Errorf("want 3 read-back GETs, got %d", got)
		}
		if got := api.Count(http.MethodPost, "/v1/scorecard-groups"); got != 1 {
			t.Errorf("want exactly one POST, got %d", got)
		}
	})

	t.Run("a GET that always answers 404 fails after the bound", func(t *testing.T) {
		scorecardGroupPropagationTimeout = 30 * time.Millisecond
		api := newTestScorecardGroupServer(t)
		api.override = func(c testScorecardGroupCall) (int, any, bool) {
			switch {
			case c.Method == http.MethodPost:
				return http.StatusOK, map[string]any{"ok": true}, true
			case groupGET(c):
				return http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "never"}, true
			}
			return 0, nil, false
		}
		h := newTestScorecardGroupHarness(t, api)
		res, _ := h.CreateOrUpdate(h.Null(), testScorecardGroupShared("grp"), nil)
		if !testScorecardGroupHasError(res.Diagnostics) {
			t.Fatal("want an error")
		}
		if !testScorecardGroupDiagsContain(res.Diagnostics, tfprotov6.DiagnosticSeverityError, "could not be read back") {
			t.Errorf("unexpected error: %s", testScorecardGroupDiagText(res.Diagnostics))
		}
		if !res.State.IsNull() {
			t.Errorf("no state may be set, got %s", res.State)
		}
		if got := api.Count(http.MethodGet, "/v1/scorecard-groups/grp"); got < 2 {
			t.Errorf("the read-back must retry, got %d GETs", got)
		}
	})

	t.Run("Read answers 404 after one GET", func(t *testing.T) {
		scorecardGroupPropagationTimeout = 5 * time.Second
		api := newTestScorecardGroupServer(t)
		h := newTestScorecardGroupHarness(t, api)
		state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, testScorecardGroupShared("grp")))
		api.Delete("grp")
		api.Reset()
		read := h.Read(state, nil)
		if !read.State.IsNull() {
			t.Errorf("the state must be removed")
		}
		if got := len(api.Calls()); got != 1 {
			t.Errorf("Read must send exactly one GET, got %d: %+v", got, api.Calls())
		}
	})
}

// TestScorecardGroupResource_UnknownConfiguredLevels is the regression test of review finding F-1: levels that are
// configured with a value unknown at plan time, with nothing else changed, must stay unknown in the plan and must not
// be replaced by the levels of the prior state.
func TestScorecardGroupResource_UnknownConfiguredLevels(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	cfg["levels"] = testScorecardGroupUnknown{}
	plan := h.Plan(state, h.Config(cfg), nil)
	if testScorecardGroupHasError(plan.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(plan.Diagnostics))
	}
	if _, unknown := testScorecardGroupAttr(t, plan.Planned, "levels").(testScorecardGroupUnknown); !unknown {
		t.Errorf("configured levels unknown at plan time must be planned unknown, got %v", testScorecardGroupAttr(t, plan.Planned, "levels"))
	}
}

// TestScorecardGroupResource_OmittedLevelsEmptyPlan is the regression test of the live smoke failure of
// TestAccPortScorecardGroup_basic: a configuration without levels, whose group Port filled with its default levels,
// planned an update again right after apply, because Terraform core proposes null for the omitted levels and the
// framework then marked updated_at and updated_by unknown.
func TestScorecardGroupResource_OmittedLevelsEmptyPlan(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	api.defaultLevels = true
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	delete(cfg, "levels")
	state := testScorecardGroupMustApply(t, testScorecardGroupMustCreate(t, h, cfg))
	if testScorecardGroupAttr(t, state, "levels") == nil {
		t.Fatal("the state must hold the default levels Port returned")
	}
	h.ExpectEmptyPlan(state, cfg, nil)

	read := h.Read(state, nil)
	if !read.State.Equal(state) {
		t.Errorf("Read changed the state:\n%s\n%s", read.State, state)
	}
	h.ExpectEmptyPlan(read.State, cfg, nil)

	cfg["title"] = "Renamed"
	plan := h.Plan(state, h.Config(cfg), nil)
	if testScorecardGroupHasError(plan.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(plan.Diagnostics))
	}
	if _, unknown := testScorecardGroupAttr(t, plan.Planned, "updated_at").(testScorecardGroupUnknown); !unknown {
		t.Errorf("a real change must plan an unknown updated_at, got %v", testScorecardGroupAttr(t, plan.Planned, "updated_at"))
	}
	updated := testScorecardGroupMustApply(t, h.Apply(state, plan.Planned, h.Config(cfg), plan.Private))
	h.ExpectEmptyPlan(updated, cfg, nil)
}

// V-P15: a map the configuration sets is owned whole and sent as planned; a map it does not set is never sent and
// keeps whatever Port holds, whatever the update changes.
func TestScorecardGroupResource_MapOwnership(t *testing.T) {
	api := newTestScorecardGroupServer(t)
	// Port adds the owning team to the group relations of every answer.
	api.respond = func(stored map[string]any) map[string]any {
		relations := map[string]any{"$team": []any{"platform"}}
		if existing, ok := stored["groupRelations"].(map[string]any); ok {
			for k, v := range existing {
				relations[k] = v
			}
		}
		stored["groupRelations"] = relations
		return stored
	}
	h := newTestScorecardGroupHarness(t, api)
	cfg := testScorecardGroupShared("grp")
	cfg["group_properties"] = `{"owner":"platform","tier":"gold"}`
	cfg["scorecard_relations"] = `{"parent":["team-a"]}`
	created, _ := h.CreateOrUpdate(h.Null(), cfg, nil)
	state := testScorecardGroupMustApply(t, created)
	if got := testScorecardGroupAttr(t, state, "group_relations"); got != `{"$team":["platform"]}` {
		t.Errorf("the state must show the $team key Port added to a map the configuration does not set, got %v", got)
	}
	for _, call := range api.Writes() {
		body := testScorecardGroupBody(t, call)
		if _, has := body["scorecardRelations"]; !has {
			t.Fatalf("create must send the configured scorecardRelations: %s", call.Body)
		}
		if _, has := body["groupRelations"]; has {
			t.Errorf("create must not send the unset groupRelations: %s", call.Body)
		}
		if strings.Contains(string(call.Body), "null") {
			t.Errorf("create sends no null: %s", call.Body)
		}
	}
	h.ExpectEmptyPlan(state, cfg, created.Private)

	// Update: group_properties drops tier, the scorecard_relations attribute is removed.
	cfg["group_properties"] = `{"owner":"platform"}`
	delete(cfg, "scorecard_relations")
	plan := h.Plan(state, h.Config(cfg), created.Private)
	if testScorecardGroupHasError(plan.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(plan.Diagnostics))
	}
	if got := testScorecardGroupAttr(t, plan.Planned, "scorecard_relations"); got != `{"parent":["team-a"]}` {
		t.Errorf("an unset map is planned with its prior value, got %v", got)
	}
	if got := testScorecardGroupAttr(t, plan.Planned, "group_properties"); got != `{"owner":"platform"}` {
		t.Errorf("a set map is planned as configured, got %v", got)
	}
	api.Reset()
	updated := h.Apply(state, plan.Planned, h.Config(cfg), plan.Private)
	if testScorecardGroupHasError(updated.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(updated.Diagnostics))
	}
	writes := api.Writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPut {
		t.Fatalf("update must send one PUT, got %+v", writes)
	}
	body := testScorecardGroupBody(t, writes[0])
	testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, body["groupProperties"]), `{"owner":"platform"}`)
	for _, key := range []string{"scorecardRelations", "groupRelations", "scorecardProperties"} {
		if _, has := body[key]; has {
			t.Errorf("%s is not set in the configuration and must stay out of the body: %s", key, writes[0].Body)
		}
	}
	if strings.Contains(string(writes[0].Body), "null") {
		t.Errorf("no null is sent for a removed key: %s", writes[0].Body)
	}
	if got := testScorecardGroupAttr(t, updated.State, "scorecard_relations"); got != `{"parent":["team-a"]}` {
		t.Errorf("scorecard_relations must keep Port's value, got %v", got)
	}
	if got := testScorecardGroupAttr(t, updated.State, "group_relations"); got != `{"$team":["platform"]}` {
		t.Errorf("group_relations must keep Port's value, got %v", got)
	}
	h.ExpectEmptyPlan(updated.State, cfg, updated.Private)

	// A configured {} clears the map.
	cfg["group_properties"] = `{}`
	api.Reset()
	emptied, _ := h.CreateOrUpdate(updated.State, cfg, updated.Private)
	if testScorecardGroupHasError(emptied.Diagnostics) {
		t.Fatal(testScorecardGroupDiagText(emptied.Diagnostics))
	}
	writes = api.Writes()
	if len(writes) != 1 {
		t.Fatalf("expected one PUT, got %+v", writes)
	}
	testScorecardGroupJSONEqual(t, testScorecardGroupJSON(t, testScorecardGroupBody(t, writes[0])["groupProperties"]), `{}`)
	if got := testScorecardGroupAttr(t, emptied.State, "group_properties"); got != `{}` {
		t.Errorf("group_properties must be {} after the update, got %v", got)
	}
}
