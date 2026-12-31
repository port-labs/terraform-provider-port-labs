// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func blueprintPermissionsTestAssignee(roles ...string) portclient.BlueprintPermissionsAssignee {
	return portclient.BlueprintPermissionsAssignee{Users: []string{}, Roles: roles, Teams: []string{}}
}

func TestBlueprintPermissionsFlatten_fansMetadataKeysOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	admin := blueprintPermissionsTestAssignee("Admin")
	member := blueprintPermissionsTestAssignee("Member")
	document := &portclient.BlueprintPermissionsDocument{Entities: portclient.BlueprintPermissionsEntitiesDocument{
		Register:   &member,
		Unregister: &admin,
		Update:     &member,
		UpdateProperties: map[string]portclient.BlueprintPermissionsAssignee{
			"$icon": admin, "$title": member, "$team": admin, "$identifier": member,
			"example_property": admin,
		},
		UpdateRelations: map[string]portclient.BlueprintPermissionsAssignee{"example_relation": member},
	}}

	model, diags := flattenBlueprintPermissions(ctx, "bp", document, nil)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	entities := model.Entities
	if _, leaked := entities.UpdateProperties["$icon"]; leaked {
		t.Fatalf("metadata keys must not stay in update_properties: %v", entities.UpdateProperties)
	}
	if len(entities.UpdateProperties) != 1 || entities.UpdateProperties["example_property"].Roles.IsNull() {
		t.Fatalf("unexpected update_properties %v", entities.UpdateProperties)
	}
	if entities.UpdateMetadataProperties.Title == nil || !strings.Contains(entities.UpdateMetadataProperties.Title.Roles.String(), "Member") {
		t.Fatalf("$title not mapped to update_metadata_properties.title: %+v", entities.UpdateMetadataProperties)
	}
	if !entities.Read.IsNull() {
		t.Fatalf("read absent from the API must be null, got %v", entities.Read)
	}
	if len(entities.UpdateRelations) != 1 {
		t.Fatalf("unexpected update_relations %v", entities.UpdateRelations)
	}
}

func TestBlueprintPermissionsExpand_mergesMetadataAndSendsEmptiesExplicitly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	empty := &blueprintPermissionsAssigneeModel{
		Users: blueprintPermissionsStringSet(nil), Roles: blueprintPermissionsStringSet([]string{"b", "a", "a"}),
		Teams: blueprintPermissionsStringSet(nil), OwnedByTeam: types.BoolValue(true),
	}
	policy := &blueprintPermissionsPolicyAssigneeModel{
		Users: blueprintPermissionsStringSet(nil), Roles: blueprintPermissionsStringSet(nil),
		Teams: blueprintPermissionsStringSet(nil), OwnedByTeam: types.BoolValue(false),
		Policy: jsontypes.NewNormalizedValue(`{ "combinator": "and", "rules": [] }`),
	}
	body, diags := expandBlueprintPermissions(ctx, &blueprintPermissionsEntitiesModel{
		Read:                     types.ObjectUnknown(blueprintPermissionsReadAttrTypes()),
		Register:                 policy,
		Unregister:               policy,
		Update:                   policy,
		UpdateMetadataProperties: &blueprintPermissionsMetadataModel{Icon: empty, Title: empty, Team: empty, Identifier: empty},
		UpdateProperties:         map[string]blueprintPermissionsAssigneeModel{"example_property": *empty},
	}, nil, blueprintPermissionsOwnedKeys{}, true)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	entities := body.Entities
	if entities.Read != nil {
		t.Fatalf("an unknown (unconfigured) read must not be sent")
	}
	for _, key := range []string{"$icon", "$title", "$team", "$identifier", "example_property"} {
		if _, ok := entities.UpdateProperties[key]; !ok {
			t.Fatalf("updateProperties is missing %q: %v", key, entities.UpdateProperties)
		}
	}
	if got := entities.UpdateProperties["example_property"].Roles; len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("roles must be deduplicated and sorted, got %v", got)
	}
	if entities.UpdateRelations == nil || len(entities.UpdateRelations) != 0 {
		t.Fatalf("unset update_relations must be sent as an empty map, got %#v", entities.UpdateRelations)
	}
	if string(entities.Register.Policy) != `{"combinator":"and","rules":[]}` {
		t.Fatalf("policy must be sent compact, got %s", entities.Register.Policy)
	}

	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "null") {
		t.Fatalf("body must not carry null: %s", raw)
	}
}

func TestBlueprintPermissionsFlatten_emptyValuesRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	document := &portclient.BlueprintPermissionsDocument{Entities: portclient.BlueprintPermissionsEntitiesDocument{
		Register:         &portclient.BlueprintPermissionsAssignee{Policy: json.RawMessage(`{}`)},
		UpdateProperties: map[string]portclient.BlueprintPermissionsAssignee{},
		UpdateRelations:  map[string]portclient.BlueprintPermissionsAssignee{},
	}}

	unconfigured, diags := flattenBlueprintPermissions(ctx, "bp", document, nil)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if unconfigured.Entities.UpdateProperties != nil || unconfigured.Entities.UpdateRelations != nil {
		t.Fatalf("empty maps never configured must be null")
	}
	register := unconfigured.Entities.Register
	if register.Users.IsNull() || len(register.Users.Elements()) != 0 {
		t.Fatalf("a null list from the API must be a known empty set, got %v", register.Users)
	}
	if !register.Policy.IsNull() {
		t.Fatalf("an empty policy object must be null, got %v", register.Policy)
	}
	if !register.OwnedByTeam.Equal(types.BoolValue(false)) {
		t.Fatalf("absent ownedByTeam must be false, got %v", register.OwnedByTeam)
	}

	configured, diags := flattenBlueprintPermissions(ctx, "bp", document, &blueprintPermissionsEntitiesModel{
		UpdateProperties: map[string]blueprintPermissionsAssigneeModel{},
	})
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if configured.Entities.UpdateProperties == nil {
		t.Fatalf("a map configured as {} must stay an empty map, not become null")
	}
	if configured.Entities.UpdateRelations != nil {
		t.Fatalf("update_relations was never configured and must stay null")
	}
}

func TestBlueprintPermissionsFlatten_policyKeepsSemanticEquality(t *testing.T) {
	t.Parallel()

	stored := flattenBlueprintPermissionsPolicy(json.RawMessage(`{"rules":[],"combinator":"and"}`))
	configured := jsontypes.NewNormalizedValue(`{"combinator": "and", "rules": []}`)
	equal, diags := stored.StringSemanticEquals(context.Background(), configured)
	if diags.HasError() || !equal {
		t.Fatalf("key order and whitespace must not matter: equal=%v diags=%v", equal, diags)
	}
}

func TestBlueprintPermissionsDataSource_schemaMatchesResource(t *testing.T) {
	t.Parallel()

	resourceSchema := blueprintPermissionsResourceSchema()
	dataSourceSchema := blueprintPermissionsDataSourceSchema()
	compareBlueprintPermissionsAttributes(t, "", resourceSchema.Attributes, dataSourceSchema.Attributes)

	identifier, ok := dataSourceSchema.Attributes["blueprint_identifier"].(schema.StringAttribute)
	if !ok || !identifier.Required {
		t.Fatalf("blueprint_identifier must be the data source's only input")
	}
}

func compareBlueprintPermissionsAttributes(t *testing.T, prefix string, resourceAttrs map[string]rschema.Attribute, dataSourceAttrs map[string]schema.Attribute) {
	t.Helper()
	if len(resourceAttrs) != len(dataSourceAttrs) {
		t.Fatalf("%s: %d resource attributes but %d data source attributes", prefix, len(resourceAttrs), len(dataSourceAttrs))
	}
	for name, attribute := range resourceAttrs {
		other, ok := dataSourceAttrs[name]
		if !ok {
			t.Fatalf("%s%s is missing from the data source", prefix, name)
		}
		if name != "blueprint_identifier" && attribute.GetDescription() != other.GetDescription() {
			t.Fatalf("%s%s: description differs", prefix, name)
		}
		if name != "blueprint_identifier" && !other.IsComputed() {
			t.Fatalf("%s%s must be Computed in the data source", prefix, name)
		}
		if !attribute.GetType().Equal(other.GetType()) {
			t.Fatalf("%s%s: type %s != %s", prefix, name, attribute.GetType(), other.GetType())
		}
		if nested, ok := attribute.(rschema.SingleNestedAttribute); ok {
			dataNested := other.(schema.SingleNestedAttribute)
			compareBlueprintPermissionsAttributes(t, prefix+name+".", nested.Attributes, dataNested.Attributes)
		}
	}
}

func TestBlueprintPermissionsResource_importIDIsValidated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := &blueprintPermissionsResource{}

	resp := &resource.ImportStateResponse{State: blueprintPermissionsNullState(ctx)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "not a blueprint,id"}, resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "expected the blueprint identifier") {
		t.Fatalf("expected an error naming the expected format, got %v", resp.Diagnostics)
	}

	resp = &resource.ImportStateResponse{State: blueprintPermissionsNullState(ctx)}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "team:platform/service"}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("a valid identifier must import: %v", resp.Diagnostics)
	}
	var state blueprintPermissionsModel
	resp.Diagnostics.Append(resp.State.Get(ctx, &state)...)
	if state.BlueprintIdentifier.ValueString() != "team:platform/service" {
		t.Fatalf("import ID not stored, got %v", state.BlueprintIdentifier)
	}
}
