// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func extensionSeededBlueprint() map[string]any {
	bp := extensionFixtureBlueprint()
	bp["schema"] = map[string]any{
		"properties": map[string]any{"nickname": map[string]any{"type": "string"}},
		"required":   []any{},
	}
	return bp
}

func TestBlueprintExtensionResource_existingKeyFailsWithoutForce(t *testing.T) {
	fake := newExtensionFakePort(extensionSeededBlueprint())
	h := newExtensionHarness(t, fake)
	props := extensionJSON(t, map[string]any{"nickname": map[string]any{"type": "string", "title": "Mine"}})

	cfg := h.config(map[string]tftypes.Value{"properties": props})
	planned := h.plan(h.null(), cfg, nil)
	extensionNoErrors(t, planned.diags)
	failed := h.apply(h.null(), cfg, planned)
	if !extensionHasDiagnostic(failed.diags, tfprotov6.DiagnosticSeverityError, "nickname") ||
		!extensionHasDiagnostic(failed.diags, tfprotov6.DiagnosticSeverityError, "force = true") {
		t.Fatalf("an existing unowned key must fail naming the key and force, got %v", failed.diags)
	}
	if len(fake.patches()) != 0 {
		t.Fatal("a conflict must not write")
	}

	forced := h.config(map[string]tftypes.Value{"properties": props, "force": extensionBool(true)})
	applied := h.planAndApply(h.null(), forced, nil)
	if got := extensionAttrJSON(t, applied.state, "properties"); got["nickname"] == nil {
		t.Fatalf("force must adopt the key, got %v", got)
	}
	if !extensionAttrs(t, applied.state)["force"].Equal(extensionBool(true)) {
		t.Fatalf("force is kept in state, got %v", applied.state)
	}
}

func TestBlueprintExtensionResource_portManagedKeyIsRefusedEvenWithForce(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	fake.structure = map[string]any{
		"identifier": extensionTestBlueprintID,
		"schema":     map[string]any{"properties": map[string]any{"email": map[string]any{"type": "string"}}},
	}
	h := newExtensionHarness(t, fake)

	cfg := h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"email": map[string]any{"type": "string"}}),
		"force":      extensionBool(true),
	})
	planned := h.plan(h.null(), cfg, nil)
	extensionNoErrors(t, planned.diags)
	failed := h.apply(h.null(), cfg, planned)
	if !extensionHasDiagnostic(failed.diags, tfprotov6.DiagnosticSeverityError, "managed by Port") ||
		!extensionHasDiagnostic(failed.diags, tfprotov6.DiagnosticSeverityError, "email") {
		t.Fatalf("a Port-managed key must be refused naming the key, got %v", failed.diags)
	}
	if len(fake.patches()) != 0 {
		t.Fatal("a refused key must not write")
	}
}

func TestBlueprintExtensionResource_missingBlueprintFailsOnIdentifier(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	fake.missing = true
	h := newExtensionHarness(t, fake)

	cfg := h.config(nil)
	failed := h.apply(h.null(), cfg, h.plan(h.null(), cfg, nil))
	if !extensionHasDiagnostic(failed.diags, tfprotov6.DiagnosticSeverityError, "does not exist") {
		t.Fatalf("a missing blueprint must fail, got %v", failed.diags)
	}
}

func TestBlueprintExtensionResource_replaysRateLimitedCalls(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	fake.rateLimit = 1
	h := newExtensionHarness(t, fake)

	applied := h.planAndApply(h.null(), extensionFullConfig(h), nil)
	if got := extensionAttrJSON(t, applied.state, "properties"); got["nickname"] == nil {
		t.Fatalf("the call must succeed after a 429, got %v", applied.state)
	}
}

func TestBlueprintExtensionResource_planTimeRules(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)

	t.Run("required property that is not managed", func(t *testing.T) {
		cfg := h.config(map[string]tftypes.Value{
			"properties":          extensionJSON(t, map[string]any{"a": map[string]any{"type": "string"}}),
			"required_properties": extensionStringSet("b"),
		})
		if !extensionHasDiagnostic(h.plan(h.null(), cfg, nil).diags, tfprotov6.DiagnosticSeverityError, "not a key of `properties`") {
			t.Fatal("expected a plan error")
		}
	})
	t.Run("one key in two sections", func(t *testing.T) {
		cfg := h.config(map[string]tftypes.Value{
			"properties": extensionJSON(t, map[string]any{"a": map[string]any{"type": "string"}}),
			"relations":  extensionJSON(t, map[string]any{"a": map[string]any{"target": "_team", "required": false, "many": false}}),
		})
		if !extensionHasDiagnostic(h.plan(h.null(), cfg, nil).diags, tfprotov6.DiagnosticSeverityError, "Key used in two sections") {
			t.Fatal("expected a plan error")
		}
	})
	t.Run("property type change", func(t *testing.T) {
		first := h.planAndApply(h.null(), h.config(map[string]tftypes.Value{
			"properties": extensionJSON(t, map[string]any{"a": map[string]any{"type": "string"}}),
		}), nil)
		changed := h.config(map[string]tftypes.Value{
			"properties": extensionJSON(t, map[string]any{"a": map[string]any{"type": "number"}}),
		})
		if !extensionHasDiagnostic(h.plan(first.state, changed, first.private).diags, tfprotov6.DiagnosticSeverityError, "type cannot change") {
			t.Fatal("expected a plan error")
		}
	})
	t.Run("relation union change", func(t *testing.T) {
		rel := func(union bool) tftypes.Value {
			return h.config(map[string]tftypes.Value{
				"relations": extensionJSON(t, map[string]any{"r": map[string]any{"target": "_team", "required": false, "many": true, "union": union}}),
			})
		}
		first := h.planAndApply(h.null(), rel(false), nil)
		if !extensionHasDiagnostic(h.plan(first.state, rel(true), first.private).diags, tfprotov6.DiagnosticSeverityError, "union cannot change") {
			t.Fatal("expected a plan error")
		}
	})
}

func TestBlueprintExtensionResource_validatesConfiguration(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)

	cases := map[string]struct {
		attrs map[string]tftypes.Value
		want  string
	}{
		"invalid JSON":              {map[string]tftypes.Value{"properties": extensionString("{nope")}, "valid JSON"},
		"array document":            {map[string]tftypes.Value{"properties": extensionString("[]")}, "JSON object"},
		"null entry":                {map[string]tftypes.Value{"properties": extensionString(`{"a":null}`)}, "must be an object"},
		"scalar entry":              {map[string]tftypes.Value{"relations": extensionString(`{"a":"x"}`)}, "must be an object"},
		"bad key":                   {map[string]tftypes.Value{"properties": extensionString(`{"bad key":{"type":"string"}}`)}, "Invalid properties key"},
		"key too long":              {map[string]tftypes.Value{"properties": extensionString(`{"` + strings.Repeat("a", 101) + `":{"type":"string"}}`)}, "at most 100"},
		"property without type":     {map[string]tftypes.Value{"properties": extensionString(`{"a":{"title":"x"}}`)}, "`type` is required"},
		"property type not allowed": {map[string]tftypes.Value{"properties": extensionString(`{"a":{"type":"integer"}}`)}, "must be one of"},
		"property format":           {map[string]tftypes.Value{"properties": extensionString(`{"a":{"type":"string","format":"nope"}}`)}, "`format` must be one of"},
		"title too long":            {map[string]tftypes.Value{"properties": extensionString(`{"a":{"type":"string","title":"` + strings.Repeat("t", 101) + `"}}`)}, "`title` must be at most 100"},
		"relation without target":   {map[string]tftypes.Value{"relations": extensionString(`{"a":{"required":false,"many":false}}`)}, "`target` is required"},
		"relation without many":     {map[string]tftypes.Value{"relations": extensionString(`{"a":{"target":"x","required":false}}`)}, "`many` is required"},
		"relation unknown field":    {map[string]tftypes.Value{"relations": extensionString(`{"a":{"target":"x","required":false,"many":false,"bogus":1}}`)}, "unknown field `bogus`"},
		"relation union needs many": {map[string]tftypes.Value{"relations": extensionString(`{"a":{"target":"x","required":false,"many":false,"union":true}}`)}, "`union` needs `many`"},
		"mirror without path":       {map[string]tftypes.Value{"mirror_properties": extensionString(`{"a":{"title":"x"}}`)}, "`path` is required"},
		"mirror bad path":           {map[string]tftypes.Value{"mirror_properties": extensionString(`{"a":{"path":"nodots"}}`)}, "dotted path"},
		"calculation missing":       {map[string]tftypes.Value{"calculation_properties": extensionString(`{"a":{"type":"string"}}`)}, "`calculation` is required"},
		"calculation bad format":    {map[string]tftypes.Value{"calculation_properties": extensionString(`{"a":{"type":"string","calculation":"1","format":"timer"}}`)}, "`format` must be one of"},
		"empty required set":        {map[string]tftypes.Value{"required_properties": extensionStringSet()}, "at least 1"},
		"bad required name":         {map[string]tftypes.Value{"required_properties": extensionStringSet("bad name")}, "@_=-"},
		"bad identifier":            {map[string]tftypes.Value{"identifier": extensionString("a,b")}, "must use letters"},
		"dot identifier":            {map[string]tftypes.Value{"identifier": extensionString("..")}, ".."},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			diags := h.validate(h.config(tc.attrs))
			if len(extensionErrors(diags)) == 0 {
				t.Fatalf("expected a validation error, got none")
			}
			if !extensionHasDiagnostic(diags, tfprotov6.DiagnosticSeverityError, tc.want) {
				t.Fatalf("expected an error containing %q, got %v", tc.want, diags)
			}
		})
	}

	valid := h.config(map[string]tftypes.Value{
		"properties":             extensionJSON(t, map[string]any{"a@b_c=d-e": map[string]any{"type": "string", "format": "url"}}),
		"mirror_properties":      extensionJSON(t, map[string]any{"m": map[string]any{"path": "squad.name"}}),
		"calculation_properties": extensionJSON(t, map[string]any{"c": map[string]any{"type": "number", "calculation": ".properties.a"}}),
		"relations":              extensionJSON(t, map[string]any{"r": map[string]any{"target": "_team", "required": true, "many": true, "union": true}}),
	})
	extensionNoErrors(t, h.validate(valid))
}

func TestBlueprintExtensionResource_importRejectsMalformedID(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)

	for _, id := range []string{"", "a,b", ".."} {
		resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: "port_blueprint_extension", ID: id})
		if err != nil {
			t.Fatal(err)
		}
		if !extensionHasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "Expected the identifier of the blueprint") {
			t.Fatalf("ID %q must fail naming the expected format, got %v", id, resp.Diagnostics)
		}
	}
}

func TestBlueprintExtensionResource_deleteWithNothingOwnedSendsNothing(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	h := newExtensionHarness(t, fake)
	created := h.planAndApply(h.null(), h.config(nil), nil)

	destroy := h.apply(created.state, h.null(), extensionPlanResult{planned: h.null(), private: created.private})
	extensionNoErrors(t, destroy.diags)
	if len(fake.patches()) != 0 {
		t.Fatal("destroy of an extension that owns nothing must not write")
	}
}

func TestBlueprintExtensionResource_destroyKeepsForeignKeysAndBlueprint(t *testing.T) {
	fake := newExtensionFakePort(extensionSeededBlueprint())
	h := newExtensionHarness(t, fake)
	created := h.planAndApply(h.null(), h.config(map[string]tftypes.Value{
		"properties": extensionJSON(t, map[string]any{"mine": map[string]any{"type": "string"}}),
	}), nil)

	destroy := h.apply(created.state, h.null(), extensionPlanResult{planned: h.null(), private: created.private})
	extensionNoErrors(t, destroy.diags)
	props := fake.blueprint["schema"].(map[string]any)["properties"].(map[string]any)
	if _, ok := props["mine"]; ok {
		t.Fatal("the owned key must be removed on destroy")
	}
	if _, ok := props["nickname"]; !ok {
		t.Fatal("a foreign key must survive destroy")
	}
}

func TestBlueprintExtensionDataSource_returnsEveryKeyExceptPortManaged(t *testing.T) {
	bp := extensionSeededBlueprint()
	bp["schema"].(map[string]any)["properties"].(map[string]any)["email"] = map[string]any{"type": "string"}
	bp["schema"].(map[string]any)["required"] = []any{"email", "nickname"}
	fake := newExtensionFakePort(bp)
	fake.structure = map[string]any{
		"schema": map[string]any{"properties": map[string]any{"email": map[string]any{"type": "string"}}, "required": []any{"email"}},
	}
	h := newExtensionHarness(t, fake)

	cfg := extensionObject(h.dsType, map[string]tftypes.Value{"identifier": extensionString(extensionTestBlueprintID)})
	resp, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_blueprint_extension", Config: extensionDynamic(t, h.dsType, cfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	extensionNoErrors(t, resp.Diagnostics)
	state, err := resp.State.Unmarshal(h.dsType)
	if err != nil {
		t.Fatal(err)
	}
	props := extensionAttrJSON(t, state, "properties")
	if len(props) != 1 || props["nickname"] == nil {
		t.Fatalf("the data source must exclude Port-managed keys, got %v", props)
	}
	if !extensionAttrs(t, state)["required_properties"].Equal(extensionStringSet("nickname")) {
		t.Fatalf("unexpected required_properties %v", extensionAttrs(t, state)["required_properties"])
	}
}

func TestBlueprintExtensionDataSource_notFoundIsAnError(t *testing.T) {
	fake := newExtensionFakePort(extensionFixtureBlueprint())
	fake.missing = true
	h := newExtensionHarness(t, fake)

	cfg := extensionObject(h.dsType, map[string]tftypes.Value{"identifier": extensionString(extensionTestBlueprintID)})
	resp, err := h.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_blueprint_extension", Config: extensionDynamic(t, h.dsType, cfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !extensionHasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "No blueprint") {
		t.Fatalf("zero matches must be an error, got %v", resp.Diagnostics)
	}
}
