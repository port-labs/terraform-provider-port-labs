// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// A no-op plan after an import does not persist private data, so Terraform destroys with none recorded.
func TestBlueprintExtensionRepro_DestroyWithoutRecordedOwnershipWarns(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{"configured": map[string]any{"type": "string"}},
		"required":   []any{},
	}
	fake := newExtensionFakePort(bp)
	h := newExtensionHarness(t, fake)

	imported := h.importThenRead(extensionTestBlueprintID)
	extensionNoErrors(t, imported.diags)

	destroy := h.apply(imported.state, h.null(), extensionPlanResult{planned: h.null()})
	extensionNoErrors(t, destroy.diags)
	if !extensionHasDiagnostic(destroy.diags, tfprotov6.DiagnosticSeverityWarning, "configured") {
		t.Fatalf("destroy with no recorded ownership must warn naming the keys that stay in Port, diags=%v", destroy.diags)
	}
	if len(fake.patches()) != 0 {
		t.Fatalf("destroy without recorded ownership must send nothing, got %v", fake.patches())
	}
}

// The first plan after an import records the configured keys that Port already holds, so the first Update or Delete
// owns exactly those keys and never an unconfigured one.
func TestBlueprintExtensionRepro_ModifyPlanRecordsOwnedKeysAfterImport(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{
			"configured": map[string]any{"type": "string"},
			"foreign":    map[string]any{"type": "string"},
		},
		"required": []any{},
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

	var private map[string][]byte
	if err := json.Unmarshal(planned.private, &private); err != nil {
		t.Fatalf("the plan after an import must record owned keys in private state, got %q: %v", planned.private, err)
	}
	var got blueprintExtensionOwned
	if err := json.Unmarshal(private[blueprintExtensionPrivateKey], &got); err != nil {
		t.Fatal(err)
	}
	if !got.has(blueprintExtensionSectionProperties, "configured") || got.has(blueprintExtensionSectionProperties, "foreign") {
		t.Fatalf("only the configured key may be owned, got %+v", got)
	}

	destroy := h.apply(imported.state, h.null(), extensionPlanResult{planned: h.null(), private: planned.private})
	extensionNoErrors(t, destroy.diags)
	fake.mu.Lock()
	props := fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)
	_, configuredLeft := props["configured"]
	_, foreignLeft := props["foreign"]
	fake.mu.Unlock()
	if configuredLeft || !foreignLeft {
		t.Fatalf("destroy must reset the configured key and keep the unconfigured one, configured=%v foreign=%v", configuredLeft, foreignLeft)
	}
}

// Port answered 422 `"schema" must have required property 'properties'` to {"schema":{"required":["base"]}}: the
// required array must travel with schema.properties.
func TestBlueprintExtensionRepro_RequiredIsSentWithProperties(t *testing.T) {
	plan := newBlueprintExtensionDocs()
	plan.required = []string{"mine"}
	remote := newBlueprintExtensionDocs()
	remote.required = []string{"base"}

	body := buildBlueprintExtensionPatch(plan, newBlueprintExtensionDocs(), blueprintExtensionOwnedFromDocs(newBlueprintExtensionDocs()), remote)
	want := map[string]any{"schema": map[string]any{"properties": map[string]any{}, "required": []string{"base", "mine"}}}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("schema.required must be sent with schema.properties:\ngot  %v\nwant %v", body, want)
	}

	reset := buildBlueprintExtensionPatch(newBlueprintExtensionDocs(), plan, blueprintExtensionOwnedFromDocs(plan), remote)
	wantReset := map[string]any{"schema": map[string]any{"properties": map[string]any{}, "required": []string{"base"}}}
	if !reflect.DeepEqual(reset, wantReset) {
		t.Fatalf("resetting required must also carry schema.properties:\ngot  %v\nwant %v", reset, wantReset)
	}
}

// Port answered 422 `"schema/properties/nickname/description" must be string` to a nested null: the PATCH body never
// holds a nested null, and the plan refuses the removal instead.
func TestBlueprintExtensionRepro_NestedFieldRemovalIsRefusedAtPlan(t *testing.T) {
	prior := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"nickname": map[string]any{"type": "string", "title": "Nickname", "description": "Display name"},
	})
	ownedPrior := blueprintExtensionOwnedFromDocs(prior)
	planned := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"nickname": map[string]any{"type": "string", "title": "Handle"},
	})

	body := buildBlueprintExtensionPatch(planned, prior, blueprintExtensionOwnedFromDocs(prior), newBlueprintExtensionDocs())
	nickname := body["schema"].(map[string]any)["properties"].(map[string]any)["nickname"].(map[string]any)
	for field, value := range nickname {
		if value == nil {
			t.Fatalf("nested null for %q must never be sent: %v", field, nickname)
		}
	}

	problems := blueprintExtensionPlanChecks(planned, false, true, &prior, &ownedPrior)
	if len(problems) != 1 || problems[0].summary != "Nested field cannot be removed in place" {
		t.Fatalf("removing description must be a plan error, got %v", problems)
	}

	changed := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"nickname": map[string]any{"type": "string", "title": "Handle", "description": "Public handle", "format": ""},
	})
	if problems := blueprintExtensionPlanChecks(changed, false, true, &prior, &ownedPrior); len(problems) != 0 {
		t.Fatalf("changing a nested field is allowed, got %v", problems)
	}
}

// Port omits `union: false` from the relation it returns; the configured default is not a difference.
func TestBlueprintExtensionRepro_ConfiguredFalseDefaultIsNotDropped(t *testing.T) {
	configured := map[string]any{"target": "_team", "required": false, "many": true, "union": false}
	remote := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{
		"link": map[string]any{"target": "_team", "required": false, "many": true},
	})
	prior := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{"link": configured})
	owned := blueprintExtensionOwnedFromDocs(prior)
	ownedPrior := owned

	got := flattenBlueprintExtension(remote, newBlueprintExtensionDocs(), &owned, prior)
	if !reflect.DeepEqual(got.section(blueprintExtensionSectionRelations)["link"], configured) {
		t.Fatalf("configured union=false must stay in state, got %v", got.section(blueprintExtensionSectionRelations))
	}

	unchanged := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{
		"link": map[string]any{"target": "_team", "required": false, "many": true},
	})
	if problems := blueprintExtensionPlanChecks(unchanged, false, true, &prior, &ownedPrior); len(problems) != 0 {
		t.Fatalf("an absent union equals false, got %v", problems)
	}
}

// Port merges `schema.required` by index and answers 422 `"schema/required" must be array` to `required: null`, so no
// PATCH removes a name: the plan refuses dropping a name whose property stays and nothing is sent.
func TestBlueprintExtensionRepro_DroppedRequiredNameIsRefusedAtPlan(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{"properties": map[string]any{"base": map[string]any{"type": "string"}}, "required": []any{"base"}}
	fake := newExtensionFakePort(bp)
	fake.mergeArrays = true
	h := newExtensionHarness(t, fake)

	props := extensionJSON(t, map[string]any{"mine": map[string]any{"type": "string"}})
	created := h.planAndApply(h.null(), h.config(map[string]tftypes.Value{
		"properties":          props,
		"required_properties": extensionStringSet("mine"),
	}), nil)

	before := len(fake.patches())
	planned := h.plan(created.state, h.config(map[string]tftypes.Value{"properties": props}), created.private)
	if !extensionHasDiagnostic(planned.diags, tfprotov6.DiagnosticSeverityError, "Required name cannot be removed in place") {
		t.Fatalf("dropping a required name whose property stays must fail at plan, got %v", planned.diags)
	}
	if len(fake.patches()) != before {
		t.Fatalf("the plan must send nothing, patches=%v", fake.patches())
	}
}

// Dropping a name together with its property sends no `required: null`; a name Port keeps in its merged array is
// reported as a warning, never as an error (the old write answered 422 here).
func TestBlueprintExtensionRepro_RequiredNameDroppedWithItsProperty(t *testing.T) {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{"properties": map[string]any{"base": map[string]any{"type": "string"}}, "required": []any{"base"}}
	fake := newExtensionFakePort(bp)
	fake.mergeArrays = true
	h := newExtensionHarness(t, fake)

	created := h.planAndApply(h.null(), h.config(map[string]tftypes.Value{
		"properties":          extensionJSON(t, map[string]any{"mine": map[string]any{"type": "string"}, "other": map[string]any{"type": "string"}}),
		"required_properties": extensionStringSet("mine", "other"),
	}), nil)

	cfg := h.config(map[string]tftypes.Value{
		"properties":          extensionJSON(t, map[string]any{"mine": map[string]any{"type": "string"}}),
		"required_properties": extensionStringSet("mine"),
	})
	planned := h.plan(created.state, cfg, created.private)
	extensionNoErrors(t, planned.diags)
	applied := h.apply(created.state, cfg, planned)
	extensionNoErrors(t, applied.diags)
	if !extensionHasDiagnostic(applied.diags, tfprotov6.DiagnosticSeverityWarning, "Required names stay in Port") {
		t.Fatalf("a name Port keeps must be reported as a warning, got %v", applied.diags)
	}
	for _, p := range fake.patches() {
		if schemaBody, ok := p.Body["schema"].(map[string]any); ok {
			if v, present := schemaBody["required"]; present && v == nil {
				t.Fatalf("required: null must never be sent, got %v", p.Body)
			}
		}
	}
}
