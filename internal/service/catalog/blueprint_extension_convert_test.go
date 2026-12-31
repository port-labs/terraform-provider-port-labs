// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"reflect"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func extensionDocsWith(section string, entries map[string]any) blueprintExtensionDocs {
	d := newBlueprintExtensionDocs()
	d.sections[section] = entries
	return d
}

func TestBlueprintExtensionFlatten_serverDefaultsKeepConfiguredText(t *testing.T) {
	configured := map[string]any{"type": "string", "title": "Nickname"}
	remote := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"nickname": map[string]any{"type": "string", "title": "Nickname", "visible": true, "enum": []any{}, "spec": nil},
	})
	prior := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{"nickname": configured})
	owned := blueprintExtensionOwnedFromDocs(prior)

	flat := flattenBlueprintExtension(remote, newBlueprintExtensionDocs(), &owned, prior)
	if got := flat.section(blueprintExtensionSectionProperties)["nickname"]; !reflect.DeepEqual(got, configured) {
		t.Fatalf("a server default must not replace the configured entry, got %v", got)
	}
}

func TestBlueprintExtensionFlatten_driftShowsRemoteValue(t *testing.T) {
	remote := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"nickname": map[string]any{"type": "string", "title": "Changed in the UI"},
	})
	prior := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"nickname": map[string]any{"type": "string", "title": "Nickname"},
	})
	owned := blueprintExtensionOwnedFromDocs(prior)

	flat := flattenBlueprintExtension(remote, newBlueprintExtensionDocs(), &owned, prior)
	entry := flat.section(blueprintExtensionSectionProperties)["nickname"].(map[string]any)
	if entry["title"] != "Changed in the UI" {
		t.Fatalf("drift on a configured field must show the remote value, got %v", entry)
	}
}

func TestBlueprintExtensionFlatten_ownershipAndProtectedKeys(t *testing.T) {
	remote := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"mine":    map[string]any{"type": "string"},
		"foreign": map[string]any{"type": "number"},
		"email":   map[string]any{"type": "string"},
	})
	remote.required = []string{"email", "mine", "foreign"}
	structure := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{"email": map[string]any{"type": "string"}})
	structure.required = []string{"email"}

	owned := blueprintExtensionOwned{
		Sections: map[string][]string{blueprintExtensionSectionProperties: {"mine"}},
		Required: []string{"mine"},
	}
	flat := flattenBlueprintExtension(remote, structure, &owned, newBlueprintExtensionDocs())
	if keys := sortedMapKeys(flat.section(blueprintExtensionSectionProperties)); !reflect.DeepEqual(keys, []string{"mine"}) {
		t.Fatalf("only owned keys are read, got %v", keys)
	}
	if !reflect.DeepEqual(flat.required, []string{"mine"}) {
		t.Fatalf("only owned required names are read, got %v", flat.required)
	}

	all := flattenBlueprintExtension(remote, structure, nil, newBlueprintExtensionDocs())
	if keys := sortedMapKeys(all.section(blueprintExtensionSectionProperties)); !reflect.DeepEqual(keys, []string{"foreign", "mine"}) {
		t.Fatalf("an import reads every key Port does not manage, got %v", keys)
	}
	if !reflect.DeepEqual(all.required, []string{"foreign", "mine"}) {
		t.Fatalf("Port-managed required names are excluded, got %v", all.required)
	}
}

func TestBlueprintExtensionFlatten_prunesServerEmpties(t *testing.T) {
	remote := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{
		"squad": map[string]any{"target": "_team", "many": false, "required": false, "description": nil, "spec": map[string]any{}, "enum": []any{}},
	})
	flat := flattenBlueprintExtension(remote, newBlueprintExtensionDocs(), nil, newBlueprintExtensionDocs())
	want := map[string]any{"target": "_team", "many": false, "required": false}
	if got := flat.section(blueprintExtensionSectionRelations)["squad"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("null, {} and [] values must be omitted while false stays, got %v", got)
	}
}

func TestBlueprintExtensionSectionValue_emptyAndNull(t *testing.T) {
	if v, err := blueprintExtensionSectionValue(map[string]any{}, jsontypes.NewNormalizedNull()); err != nil || !v.IsNull() {
		t.Fatalf("empty result with null prior must be null, got %v %v", v, err)
	}
	prior := jsontypes.NewNormalizedValue("{}")
	if v, err := blueprintExtensionSectionValue(map[string]any{}, prior); err != nil || v.ValueString() != "{}" {
		t.Fatalf("a configured {} must round-trip, got %v %v", v, err)
	}
	v, err := blueprintExtensionSectionValue(map[string]any{"b": map[string]any{}, "a": map[string]any{"x": 1}}, prior)
	if err != nil || v.ValueString() != `{"a":{"x":1},"b":{}}` {
		t.Fatalf("output must be canonical JSON, got %v %v", v, err)
	}
}

func TestBlueprintExtensionPatch_sendsOnlyChangedKeys(t *testing.T) {
	unchanged := map[string]any{"type": "string"}
	plan := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"same":    unchanged,
		"changed": map[string]any{"type": "number", "title": "New"},
		"fresh":   map[string]any{"type": "boolean"},
	})
	state := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{
		"same":    unchanged,
		"changed": map[string]any{"type": "number", "title": "Old", "description": "dropped"},
		"gone":    map[string]any{"type": "string"},
	})
	priorOwned := blueprintExtensionOwnedFromDocs(state)

	body := buildBlueprintExtensionPatch(plan, state, priorOwned, newBlueprintExtensionDocs())
	props := body["schema"].(map[string]any)["properties"].(map[string]any)
	want := map[string]any{
		"changed": map[string]any{"type": "number", "title": "New"},
		"fresh":   map[string]any{"type": "boolean"},
		"gone":    nil,
	}
	if !reflect.DeepEqual(props, want) {
		t.Fatalf("unexpected PATCH properties:\ngot  %v\nwant %v", props, want)
	}
	if _, ok := body["schema"].(map[string]any)["required"]; ok {
		t.Fatal("required must not be sent when no required name changed")
	}

	if body := buildBlueprintExtensionPatch(plan, plan, blueprintExtensionOwnedFromDocs(plan), newBlueprintExtensionDocs()); len(body) != 0 {
		t.Fatalf("an unchanged plan must send nothing, got %v", body)
	}
}

func TestBlueprintExtensionPatch_requiredKeepsPortManagedNames(t *testing.T) {
	remote := newBlueprintExtensionDocs()
	remote.required = []string{"email", "old"}
	plan := newBlueprintExtensionDocs()
	plan.required = []string{"fresh"}
	owned := blueprintExtensionOwned{Required: []string{"old"}}

	body := buildBlueprintExtensionPatch(plan, newBlueprintExtensionDocs(), owned, remote)
	got := body["schema"].(map[string]any)["required"].([]string)
	if !reflect.DeepEqual(got, []string{"email", "fresh"}) {
		t.Fatalf("required must keep Port-managed names, drop the owned name and add the new one, got %v", got)
	}
}

func TestBlueprintExtensionConflictsAndProtectedKeys(t *testing.T) {
	plan := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{
		"squad": map[string]any{}, "mine": map[string]any{}, "imported": map[string]any{}, "free": map[string]any{},
	})
	remote := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{
		"squad": map[string]any{}, "mine": map[string]any{}, "imported": map[string]any{},
	})
	state := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{"imported": map[string]any{}})
	owned := blueprintExtensionOwned{Sections: map[string][]string{blueprintExtensionSectionRelations: {"mine"}}}

	conflicts := blueprintExtensionConflicts(plan, state, owned, remote)
	if len(conflicts) != 1 || conflicts[0].key != "squad" {
		t.Fatalf("only an existing key that is neither owned nor imported conflicts, got %v", conflicts)
	}
	structure := extensionDocsWith(blueprintExtensionSectionRelations, map[string]any{"squad": map[string]any{}})
	if protected := blueprintExtensionProtectedKeys(plan, structure); len(protected) != 1 || protected[0].key != "squad" {
		t.Fatalf("a key of the structure is protected, got %v", protected)
	}
}

func TestBlueprintExtensionPlanChecks(t *testing.T) {
	plan := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{"a": map[string]any{"type": "string"}})
	plan.sections[blueprintExtensionSectionRelations] = map[string]any{"a": map[string]any{}, "r": map[string]any{"union": true}}
	plan.required = []string{"missing"}

	state := extensionDocsWith(blueprintExtensionSectionProperties, map[string]any{"a": map[string]any{"type": "number"}})
	state.sections[blueprintExtensionSectionRelations] = map[string]any{"r": map[string]any{}}

	ownedState := blueprintExtensionOwnedFromDocs(state)
	var got []string
	for _, p := range blueprintExtensionPlanChecks(plan, true, true, &state, &ownedState) {
		got = append(got, p.attribute+": "+p.summary)
	}
	sort.Strings(got)
	want := []string{
		"properties: Property type cannot change in place",
		"relations: Key used in two sections",
		"relations: Relation union cannot change after create",
		"required_properties: Required property is not managed by this resource",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected plan problems:\ngot  %v\nwant %v", got, want)
	}
	if problems := blueprintExtensionPlanChecks(plan, true, false, nil, nil); len(problems) != 1 {
		t.Fatalf("an unknown properties document skips the required check, got %v", problems)
	}
}

func TestBlueprintExtensionModelsMatchSchema(t *testing.T) {
	tags := func(model any) []string {
		var out []string
		typ := reflect.TypeOf(model)
		for i := 0; i < typ.NumField(); i++ {
			out = append(out, typ.Field(i).Tag.Get("tfsdk"))
		}
		sort.Strings(out)
		return out
	}
	resourceAttrs := func() []string {
		var out []string
		for name := range blueprintExtensionResourceSchema().Attributes {
			out = append(out, name)
		}
		sort.Strings(out)
		return out
	}()
	dataSourceAttrs := func() []string {
		var out []string
		for name := range blueprintExtensionDataSourceSchema().Attributes {
			out = append(out, name)
		}
		sort.Strings(out)
		return out
	}()
	if got := tags(blueprintExtensionModel{}); !reflect.DeepEqual(got, resourceAttrs) {
		t.Fatalf("resource model tags %v != schema %v", got, resourceAttrs)
	}
	if got := tags(blueprintExtensionDataSourceModel{}); !reflect.DeepEqual(got, dataSourceAttrs) {
		t.Fatalf("data source model tags %v != schema %v", got, dataSourceAttrs)
	}
}

func TestBlueprintExtensionSchema_hasNoComputedOrDefault(t *testing.T) {
	for name, attribute := range blueprintExtensionResourceSchema().Attributes {
		if attribute.IsComputed() {
			t.Fatalf("%s must not be Computed: the contract has no server-filled attribute", name)
		}
	}
	if !blueprintExtensionResourceSchema().Attributes["identifier"].IsRequired() {
		t.Fatal("identifier must be Required")
	}
}

func TestBlueprintExtensionDocs_fromValuesIgnoresUnknown(t *testing.T) {
	values := map[string]jsontypes.Normalized{
		blueprintExtensionSectionProperties: jsontypes.NewNormalizedUnknown(),
		blueprintExtensionSectionRelations:  jsontypes.NewNormalizedValue(`{"r":{"target":"x","many":false,"required":false}}`),
	}
	required := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("b"), types.StringUnknown(), types.StringValue("a")})
	d, diags := blueprintExtensionDocsFromValues(values, required, types.BoolUnknown())
	if diags.HasError() {
		t.Fatal(diags)
	}
	if len(d.section(blueprintExtensionSectionProperties)) != 0 || len(d.section(blueprintExtensionSectionRelations)) != 1 {
		t.Fatalf("unexpected docs %v", d.sections)
	}
	if !reflect.DeepEqual(d.required, []string{"a", "b"}) || d.includeInGlobalSearch != nil {
		t.Fatalf("unexpected required/include %v %v", d.required, d.includeInGlobalSearch)
	}
	if _, err := parseBlueprintExtensionDocument(`[1]`); err == nil {
		t.Fatal("an array is not a section document")
	}
}
