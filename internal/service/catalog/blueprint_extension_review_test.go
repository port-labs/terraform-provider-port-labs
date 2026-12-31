// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func extensionNickname() map[string]any {
	return map[string]any{"type": "string", "title": "Nickname", "description": "Display name"}
}

func extensionTeamRelation() map[string]any {
	return map[string]any{"target": "_team", "required": false, "many": true, "title": "Squad"}
}

func extensionFullConfig(h *extensionHarness) tftypes.Value {
	return h.config(map[string]tftypes.Value{
		"properties":               extensionJSON(h.t, map[string]any{"nickname": extensionNickname()}),
		"required_properties":      extensionStringSet("nickname"),
		"relations":                extensionJSON(h.t, map[string]any{"squad": extensionTeamRelation()}),
		"include_in_global_search": extensionBool(true),
	})
}

// addServerEmpties adds the null, {} and [] values Port adds on its own to every entry.
func addServerEmpties(bp map[string]any) {
	if schemaBody, ok := bp["schema"].(map[string]any); ok {
		if props, ok := schemaBody["properties"].(map[string]any); ok {
			for _, e := range props {
				if entry, ok := e.(map[string]any); ok {
					entry["enum"] = []any{}
					entry["spec"] = nil
					entry["enumColors"] = map[string]any{}
				}
			}
		}
		if _, ok := schemaBody["required"]; !ok {
			schemaBody["required"] = []any{}
		}
	}
	if rels, ok := bp["relations"].(map[string]any); ok {
		for _, e := range rels {
			if entry, ok := e.(map[string]any); ok {
				entry["description"] = nil
			}
		}
	}
}

func TestReviewBlueprintExtension_CreateReadParity(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	fake.afterPatch = addServerEmpties
	h := newExtensionHarness(t, fake)
	cfg := extensionFullConfig(h)

	created := h.planAndApply(h.null(), cfg, nil)
	read := h.read(created.state, created.private)
	extensionNoErrors(t, read.diags)
	imported := h.importThenRead(extensionTestBlueprintID)
	extensionNoErrors(t, imported.diags)

	for _, name := range []string{"identifier", "properties", "required_properties", "relations", "mirror_properties", "calculation_properties", "include_in_global_search"} {
		fromCreate, fromRead, fromImport := extensionAttrs(t, created.state)[name], extensionAttrs(t, read.state)[name], extensionAttrs(t, imported.state)[name]
		if name == "properties" || name == "relations" {
			c, r, i := extensionAttrJSON(t, created.state, name), extensionAttrJSON(t, read.state, name), extensionAttrJSON(t, imported.state, name)
			if !reflect.DeepEqual(c, r) || !reflect.DeepEqual(c, i) {
				t.Fatalf("%s differs: create=%v read=%v import=%v", name, c, r, i)
			}
			continue
		}
		if !fromCreate.Equal(fromRead) || !fromCreate.Equal(fromImport) {
			t.Fatalf("%s differs: create=%v read=%v import=%v", name, fromCreate, fromRead, fromImport)
		}
	}
	if !extensionAttrs(t, read.identity)["identifier"].Equal(extensionString(extensionTestBlueprintID)) {
		t.Fatalf("Read must set identity, got %v", read.identity)
	}
}

func TestReviewBlueprintExtension_EmptyServerValues(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["relations"] = map[string]any{}
	bp["mirrorProperties"] = map[string]any{}
	bp["calculationProperties"] = nil
	fake := newExtensionFakePort(bp)
	fake.afterPatch = addServerEmpties
	h := newExtensionHarness(t, fake)

	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"nickname": map[string]any{"type": "string"}}),
	})
	created := h.planAndApply(h.null(), cfg, nil)
	for _, state := range []tftypes.Value{created.state, h.read(created.state, created.private).state, h.importThenRead(extensionTestBlueprintID).state} {
		for _, name := range []string{"relations", "mirror_properties", "calculation_properties", "required_properties", "include_in_global_search"} {
			if v := extensionAttrs(t, state)[name]; !v.IsNull() {
				t.Fatalf("%s must be null for empty server values, got %v", name, v)
			}
		}
		if props, _ := extensionAttrString(t, state, "properties"); props == "{}" || props == "null" || strings.Contains(props, "enumColors") || strings.Contains(props, "spec") {
			t.Fatalf("properties must omit server empties, got %s", props)
		}
	}
}

func TestReviewBlueprintExtension_VolatileValues(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)
	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"nickname": extensionNickname()}),
	})

	planned := h.plan(h.null(), cfg, nil)
	extensionNoErrors(t, planned.diags)
	if !planned.planned.IsFullyKnown() || !planned.planned.Equal(cfg) {
		t.Fatalf("the plan must promise exactly the configuration, got %v", planned.planned)
	}
	created := h.planAndApply(h.null(), cfg, nil)

	fake.mu.Lock()
	fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)["foreign"] = map[string]any{"type": "number"}
	fake.blueprint["schema"].(map[string]any)["required"] = []any{"foreign"}
	fake.blueprint["relations"].(map[string]any)["other"] = map[string]any{"target": "_user", "required": false, "many": false}
	fake.blueprint["includeInGlobalSearch"] = false
	fake.mu.Unlock()

	read := h.read(created.state, created.private)
	extensionNoErrors(t, read.diags)
	if !read.state.Equal(created.state) {
		t.Fatalf("values other tools change must not enter state:\ncreate=%v\nread=%v", created.state, read.state)
	}
	if replan := h.plan(read.state, cfg, read.private); !replan.planned.Equal(read.state) {
		t.Fatalf("a foreign change must leave an empty plan, planned=%v", replan.planned)
	}
}

func TestReviewBlueprintExtension_NotFound(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)
	created := h.planAndApply(h.null(), extensionFullConfig(h), nil)

	fake.mu.Lock()
	fake.missing = true
	fake.mu.Unlock()

	read := h.read(created.state, created.private)
	extensionNoErrors(t, read.diags)
	if !extensionHasDiagnostic(read.diags, tfprotov6.DiagnosticSeverityWarning, "no longer exists") {
		t.Fatalf("Read on 404 must warn, got %v", read.diags)
	}
	if read.state.IsNull() == false {
		t.Fatalf("Read on 404 must remove the resource from state, got %v", read.state)
	}
	if got := extensionAttrs(t, read.identity)["identifier"]; !got.Equal(extensionString(extensionTestBlueprintID)) {
		t.Fatalf("Read on 404 must set identity from prior state before removal, got %v", read.identity)
	}

	destroy := h.apply(created.state, h.null(), extensionPlanResult{planned: h.null(), private: created.private})
	extensionNoErrors(t, destroy.diags)
	if !destroy.state.IsNull() {
		t.Fatalf("Delete on 404 must succeed and leave no state, got %v", destroy.state)
	}
}

func TestReviewBlueprintExtension_WriteBody(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	fake.mu.Lock()
	fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)["foreign"] = map[string]any{"type": "number"}
	fake.blueprint["schema"].(map[string]any)["required"] = []any{"foreign"}
	fake.mu.Unlock()
	h := newExtensionHarness(t, fake)

	created := h.planAndApply(h.null(), extensionFullConfig(h), nil)
	patches := fake.patches()
	if len(patches) != 1 {
		t.Fatalf("Create must send one PATCH, got %d", len(patches))
	}
	body := patches[0].Body
	wantBody := map[string]any{
		"schema": map[string]any{
			"properties": map[string]any{"nickname": extensionNickname()},
			"required":   []any{"foreign", "nickname"},
		},
		"relations":             map[string]any{"squad": extensionTeamRelation()},
		"includeInGlobalSearch": true,
	}
	if !reflect.DeepEqual(body, wantBody) {
		t.Fatalf("PATCH body must hold only the owned keys:\ngot  %v\nwant %v", body, wantBody)
	}

	updated := h.planAndApply(created.state, h.config(map[string]tftypes.Value{
		"properties":          extensionJSON(t, map[string]any{"nickname": map[string]any{"type": "string", "title": "Nickname", "description": "Public handle"}}),
		"required_properties": extensionStringSet("nickname"),
	}), created.private)
	patches = fake.patches()
	if len(patches) != 2 {
		t.Fatalf("Update must send one more PATCH, got %d", len(patches))
	}
	wantUpdate := map[string]any{
		"schema": map[string]any{
			"properties": map[string]any{"nickname": map[string]any{"type": "string", "title": "Nickname", "description": "Public handle"}},
		},
		"relations":             map[string]any{"squad": nil},
		"includeInGlobalSearch": nil,
	}
	if !reflect.DeepEqual(patches[1].Body, wantUpdate) {
		t.Fatalf("Update must null removed keys and send changed entries without nested null:\ngot  %v\nwant %v", patches[1].Body, wantUpdate)
	}
	if _, kept := fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)["foreign"]; !kept {
		t.Fatal("a foreign property must survive")
	}

	destroy := h.apply(updated.state, h.null(), extensionPlanResult{planned: h.null(), private: updated.private})
	extensionNoErrors(t, destroy.diags)
	patches = fake.patches()
	wantDestroy := map[string]any{"schema": map[string]any{"properties": map[string]any{"nickname": nil}, "required": []any{"foreign"}}}
	if len(patches) != 3 || !reflect.DeepEqual(patches[2].Body, wantDestroy) {
		t.Fatalf("Destroy must reset only the owned keys, got %v", patches)
	}

	for _, r := range fake.recorded() {
		if r.Method != http.MethodGet && r.Method != http.MethodPatch {
			t.Fatalf("only GET and PATCH are allowed, got %s %s", r.Method, r.Path)
		}
		if strings.Contains(r.Query, "upsert") {
			t.Fatalf("a write must never upsert: %s", r.Query)
		}
	}
}

func TestReviewBlueprintExtension_MinimalConfig(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)
	cfg := h.config(nil)

	extensionNoErrors(t, h.validate(cfg))
	planned := h.plan(h.null(), cfg, nil)
	extensionNoErrors(t, planned.diags)
	if !planned.planned.Equal(cfg) {
		t.Fatalf("minimal plan must equal the configuration, got %v", planned.planned)
	}
	applied := h.planAndApply(h.null(), cfg, nil)
	if len(fake.patches()) != 0 {
		t.Fatal("an identifier-only configuration must send no PATCH")
	}
	if replan := h.plan(applied.state, cfg, applied.private); !replan.planned.Equal(applied.state) {
		t.Fatalf("second plan must be empty, planned=%v state=%v", replan.planned, applied.state)
	}

	dsConfig := extensionObject(h.dsType, map[string]tftypes.Value{"identifier": extensionString(extensionTestBlueprintID)})
	validated, err := h.server.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{
		TypeName: "port_blueprint_extension", Config: extensionDynamic(t, h.dsType, dsConfig),
	})
	if err != nil {
		t.Fatal(err)
	}
	extensionNoErrors(t, validated.Diagnostics)
	read, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_blueprint_extension", Config: extensionDynamic(t, h.dsType, dsConfig),
	})
	if err != nil {
		t.Fatal(err)
	}
	extensionNoErrors(t, read.Diagnostics)
	state, err := read.State.Unmarshal(h.dsType)
	if err != nil {
		t.Fatal(err)
	}
	if v := extensionAttrs(t, state)["properties"]; !v.IsNull() {
		t.Fatalf("an empty blueprint reads as null, got %v", v)
	}
}

func TestReviewBlueprintExtension_ImportOwnership(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{
			"configured": map[string]any{"type": "string"},
			"foreign":    map[string]any{"type": "number"},
		},
		"required": []any{},
	}
	fake := newExtensionFakePort(bp)
	h := newExtensionHarness(t, fake)

	imported := h.importThenRead(extensionTestBlueprintID)
	extensionNoErrors(t, imported.diags)
	if props := extensionAttrJSON(t, imported.state, "properties"); len(props) != 2 {
		t.Fatalf("an import may read every key, got %v", props)
	}

	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"configured": map[string]any{"type": "string", "title": "Configured"}}),
	})
	applied := h.planAndApply(imported.state, cfg, imported.private)
	for _, patch := range fake.patches() {
		raw, _ := json.Marshal(patch.Body)
		if strings.Contains(string(raw), "foreign") {
			t.Fatalf("no request may name an unconfigured key, not even as null: %s", raw)
		}
	}
	if props := extensionAttrJSON(t, applied.state, "properties"); len(props) != 1 || props["configured"] == nil {
		t.Fatalf("only the configured key may stay in state, got %v", props)
	}

	fake.mu.Lock()
	fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)["later"] = map[string]any{"type": "boolean"}
	fake.mu.Unlock()
	read := h.read(applied.state, applied.private)
	extensionNoErrors(t, read.diags)
	if props := extensionAttrJSON(t, read.state, "properties"); len(props) != 1 {
		t.Fatalf("a key another tool adds later must never enter state, got %v", props)
	}
	if _, kept := fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)["foreign"]; !kept {
		t.Fatal("the unconfigured key must still exist in Port")
	}
}

// An import whose configuration names every key Port holds (the shape `import` blocks with generated configuration
// produce) plans no change, so no apply records the configured keys as owned. Destroy must then reset the configured
// keys or warn that keys stay in Port; a silent no-op leaves them behind.
func TestReviewBlueprintExtension_ImportEmptyPlanOwnership(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{"configured": map[string]any{"type": "string"}},
		"required":   []any{},
	}
	fake := newExtensionFakePort(bp)
	h := newExtensionHarness(t, fake)

	imported := h.importThenRead(extensionTestBlueprintID)
	extensionNoErrors(t, imported.diags)
	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"configured": map[string]any{"type": "string"}}),
	})
	planned := h.plan(imported.state, cfg, imported.private)
	extensionNoErrors(t, planned.diags)
	if !planned.planned.Equal(imported.state) {
		t.Fatalf("precondition: the plan after import must be empty, planned=%v state=%v", planned.planned, imported.state)
	}

	destroy := h.apply(imported.state, h.null(), extensionPlanResult{planned: h.null(), private: planned.private})
	extensionNoErrors(t, destroy.diags)
	fake.mu.Lock()
	_, still := fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)["configured"]
	fake.mu.Unlock()
	if still && !extensionHasDiagnostic(destroy.diags, tfprotov6.DiagnosticSeverityWarning, "configured") {
		t.Fatalf("destroy after an import with an empty plan must reset the configured key or warn that it stays in Port, patches=%v diags=%v", fake.patches(), destroy.diags)
	}
}

// An import adopts a blueprint whose property Port already lists as required; the configuration manages the property
// but not `required_properties`. The plan must not refuse a change the resource does not own.
func TestReviewBlueprintExtension_ImportRequiredNotConfigured(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{"configured": map[string]any{"type": "string", "title": "Configured", "description": "From Port"}},
		"required":   []any{"configured"},
	}
	fake := newExtensionFakePort(bp)
	h := newExtensionHarness(t, fake)

	imported := h.importThenRead(extensionTestBlueprintID)
	extensionNoErrors(t, imported.diags)
	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"configured": map[string]any{"type": "string", "title": "Configured"}}),
	})
	planned := h.plan(imported.state, cfg, imported.private)
	for _, d := range extensionErrors(planned.diags) {
		t.Errorf("plan error: %s: %s", d.Summary, d.Detail)
	}
}

// After an import, a configuration that is a subset of Port's entry (no Port-set description, no required name) and
// changes one value must apply: no plan refusal, no inconsistent result, and no request naming what the configuration
// never set.
func TestReviewBlueprintExtension_ImportSubsetEntryApplies(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{"configured": map[string]any{"type": "string", "title": "Configured", "description": "From Port"}},
		"required":   []any{"configured"},
	}
	fake := newExtensionFakePort(bp)
	h := newExtensionHarness(t, fake)

	imported := h.importThenRead(extensionTestBlueprintID)
	extensionNoErrors(t, imported.diags)
	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"configured": map[string]any{"type": "string", "title": "Renamed"}}),
	})
	applied := h.planAndApply(imported.state, cfg, imported.private)
	for _, patch := range fake.patches() {
		raw, _ := json.Marshal(patch.Body)
		if strings.Contains(string(raw), "required") || strings.Contains(string(raw), "null") {
			t.Errorf("request must not name required or null: %s", raw)
		}
	}
	read := h.read(applied.state, applied.private)
	extensionNoErrors(t, read.diags)
	if !read.state.Equal(applied.state) {
		t.Fatalf("a refresh after the apply must keep state: %v vs %v", read.state, applied.state)
	}
	again := h.plan(read.state, cfg, read.private)
	extensionNoErrors(t, again.diags)
	if !again.planned.Equal(read.state) {
		t.Fatalf("second plan must be empty: %v vs %v", again.planned, read.state)
	}
}
