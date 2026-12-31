// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// TestBlueprintPermissionsRepro_basicDefaultMapEntries replays the response CodeBuild 172c4d63 saw: Port returns an
// all-empty entry for every property and relation of the blueprint although the configuration declares none. The
// state after Create must keep `update_properties` and `update_relations` null (was: "was null, but now cty.MapVal").
func TestBlueprintPermissionsRepro_basicDefaultMapEntries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	empty := portclient.BlueprintPermissionsAssignee{Users: []string{}, Roles: []string{}, Teams: []string{}}
	admin := blueprintPermissionsTestAssignee("Admin")
	document := &portclient.BlueprintPermissionsDocument{Entities: portclient.BlueprintPermissionsEntitiesDocument{
		Register:         &admin,
		Unregister:       &admin,
		Update:           &admin,
		UpdateProperties: map[string]portclient.BlueprintPermissionsAssignee{"example_property": empty, "$icon": admin},
		UpdateRelations:  map[string]portclient.BlueprintPermissionsAssignee{"example_relation": empty},
	}}

	plan := &blueprintPermissionsEntitiesModel{Read: types.ObjectUnknown(blueprintPermissionsReadAttrTypes())}
	created, diags := flattenBlueprintPermissions(ctx, "bp", document, plan)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if created.Entities.UpdateProperties != nil || created.Entities.UpdateRelations != nil {
		t.Fatalf("unconfigured maps must be null: %v %v", created.Entities.UpdateProperties, created.Entities.UpdateRelations)
	}

	imported, diags := flattenBlueprintPermissions(ctx, "bp", document, nil)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if imported.Entities.UpdateProperties != nil || imported.Entities.UpdateRelations != nil {
		t.Fatalf("import must match create: %v %v", imported.Entities.UpdateProperties, imported.Entities.UpdateRelations)
	}

	configured := &blueprintPermissionsEntitiesModel{
		UpdateProperties: map[string]blueprintPermissionsAssigneeModel{"example_property": {}},
	}
	kept, diags := flattenBlueprintPermissions(ctx, "bp", document, configured)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if _, ok := kept.Entities.UpdateProperties["example_property"]; !ok || len(kept.Entities.UpdateProperties) != 1 {
		t.Fatalf("a configured empty entry must stay: %v", kept.Entities.UpdateProperties)
	}
}

// TestBlueprintPermissionsRepro_unconfiguredReadKeepsPortDefault replays CodeBuild 1710dad3 (`_basic`, step 1: "the
// non-refresh plan was not empty", `entities.read` roles/users/teams/owned_by_team/policy "-> (known after apply)").
// Port holds a default `entities.read` that the configuration never sets. The framework applies the children's
// `Default` over the prior state when `read` is unconfigured, sees a diff, and marks `read` unknown. With no config
// change, the plan against the state Create stored must be a no-op.
func TestBlueprintPermissionsRepro_unconfiguredReadKeepsPortDefault(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	ctx := context.Background()
	server := blueprintPermissionsProtoServer(t)
	config := blueprintPermissionsMinimalConfig(t, ctx, "bp")
	typ := config.Schema.Type().TerraformType(ctx)

	created := blueprintPermissionsProtoPlan(t, ctx, server, config)
	var model blueprintPermissionsModel
	if diags := created.Get(ctx, &model); diags.HasError() {
		t.Fatalf("plan.Get: %v", diags)
	}
	portDefault, diags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), blueprintPermissionsPolicyAssigneeModel{
		Users:       types.SetValueMust(types.StringType, []attr.Value{types.StringValue("someone@example.com")}),
		Roles:       types.SetValueMust(types.StringType, []attr.Value{types.StringValue("Admin"), types.StringValue("Member")}),
		Teams:       types.SetValueMust(types.StringType, []attr.Value{}),
		OwnedByTeam: types.BoolValue(false),
		Policy:      jsontypes.NewNormalizedNull(),
	})
	if diags.HasError() {
		t.Fatalf("read object: %v", diags)
	}
	model.Entities.Read = portDefault
	state := tfsdk.State{Schema: config.Schema, Raw: tftypes.NewValue(typ, nil)}
	if diags := state.Set(ctx, &model); diags.HasError() {
		t.Fatalf("state.Set: %v", diags)
	}

	resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint_permissions",
		PriorState:       blueprintPermissionsDynamic(t, typ, state.Raw),
		ProposedNewState: blueprintPermissionsDynamic(t, typ, state.Raw),
		Config:           blueprintPermissionsDynamic(t, typ, config.Raw),
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	blueprintPermissionsFailOnProtoErrors(t, resp.Diagnostics)
	planned, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatalf("unmarshal planned state: %v", err)
	}
	if !planned.Equal(state.Raw) {
		t.Fatalf("plan against unchanged state must be a no-op:\nstate:   %s\nplanned: %s", state.Raw, planned)
	}
}

// TestBlueprintPermissionsRepro_updateSendsReadOnlyWhenConfigured guards R1 (Review TF-50): the plan carries Port's
// stored `read` (UseStateForUnknown), so only the configuration decides whether Update writes it.
func TestBlueprintPermissionsRepro_updateSendsReadOnlyWhenConfigured(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	read, diags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), blueprintPermissionsPolicyAssigneeFixture("Admin"))
	if diags.HasError() {
		t.Fatalf("read object: %v", diags)
	}
	entities := &blueprintPermissionsEntitiesModel{Read: read}
	for configured, wantRead := range map[bool]bool{true: true, false: false} {
		body, diags := expandBlueprintPermissions(ctx, entities, nil, blueprintPermissionsOwnedKeys{}, configured)
		if diags.HasError() {
			t.Fatalf("expand: %v", diags)
		}
		if got := body.Entities.Read != nil; got != wantRead {
			t.Fatalf("readConfigured=%v: read sent=%v, want %v", configured, got, wantRead)
		}
	}
}

// TestBlueprintPermissionsRepro_removedKeysAreReset replays CodeBuild 857722eb (`_removeMapKeys`, step 2: "was null,
// but now cty.MapVal … example_property"). Port merges updateProperties and updateRelations by key, so the body must
// name every key that left the configuration with an empty entry; `{}` kept the old entry in Port.
func TestBlueprintPermissionsRepro_removedKeysAreReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	owned := blueprintPermissionsOwnedKeys{UpdateProperties: []string{"example_property"}, UpdateRelations: []string{"example_relation"}}
	planned := &blueprintPermissionsEntitiesModel{Read: types.ObjectNull(blueprintPermissionsReadAttrTypes())}
	body, diags := expandBlueprintPermissions(ctx, planned, nil, owned, false)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	for name, entries := range map[string]map[string]portclient.BlueprintPermissionsAssignee{
		"example_property": body.Entities.UpdateProperties,
		"example_relation": body.Entities.UpdateRelations,
	} {
		entry, ok := entries[name]
		if !ok {
			t.Fatalf("removed key %q must be sent as an empty entry: %v", name, entries)
		}
		if !blueprintPermissionsAssigneeIsEmpty(entry) || entry.Users == nil || entry.Roles == nil || entry.Teams == nil {
			t.Fatalf("removed key %q must carry empty lists, got %+v", name, entry)
		}
	}

	kept := &blueprintPermissionsEntitiesModel{
		Read:             types.ObjectNull(blueprintPermissionsReadAttrTypes()),
		UpdateProperties: map[string]blueprintPermissionsAssigneeModel{"example_property": *blueprintPermissionsAssigneeFixture("Member")},
	}
	body, diags = expandBlueprintPermissions(ctx, kept, nil, owned, false)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	if got := body.Entities.UpdateProperties["example_property"].Roles; len(got) != 1 || got[0] != "Member" {
		t.Fatalf("a declared key must keep its configured value, got %v", got)
	}
}

// TestBlueprintPermissionsRepro_readOwnedByTeamUnsetStaysUnknown replays CodeBuild 857722eb (`_update`,
// `_readPropertiesPreserved`, step 2: "entities.read.owned_by_team: was cty.False, but now cty.True", again in build
// 070e2ca1 after the plan took the stored value). A configured `read` that leaves `owned_by_team` unset must not
// promise a value: the plan is unknown, and Update sends the stored value (false when none).
func TestBlueprintPermissionsRepro_readOwnedByTeamUnsetStaysUnknown(t *testing.T) {
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	ctx := context.Background()
	server := blueprintPermissionsProtoServer(t)
	base := blueprintPermissionsMinimalConfig(t, ctx, "bp")
	typ := base.Schema.Type().TerraformType(ctx)

	var model blueprintPermissionsModel
	if diags := blueprintPermissionsProtoPlan(t, ctx, server, base).Get(ctx, &model); diags.HasError() {
		t.Fatalf("plan.Get: %v", diags)
	}
	roles := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("Admin"), types.StringValue("Member")})
	stored, diags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), blueprintPermissionsPolicyAssigneeModel{
		Users: types.SetValueMust(types.StringType, []attr.Value{}), Roles: roles,
		Teams: types.SetValueMust(types.StringType, []attr.Value{}), OwnedByTeam: types.BoolValue(true),
		Policy: jsontypes.NewNormalizedNull(),
	})
	if diags.HasError() {
		t.Fatalf("read object: %v", diags)
	}
	model.Entities.Read = stored
	state := blueprintPermissionsNullState(ctx)
	if diags := state.Set(ctx, &model); diags.HasError() {
		t.Fatalf("state.Set: %v", diags)
	}

	configured := model
	entities := *model.Entities
	configured.Entities = &entities
	configRead, diags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), blueprintPermissionsPolicyAssigneeModel{
		Users: types.SetNull(types.StringType), Roles: roles, Teams: types.SetNull(types.StringType),
		OwnedByTeam: types.BoolNull(), Policy: jsontypes.NewNormalizedNull(),
	})
	if diags.HasError() {
		t.Fatalf("config read object: %v", diags)
	}
	configured.Entities.Read = configRead
	config := blueprintPermissionsNullState(ctx)
	if diags := config.Set(ctx, &configured); diags.HasError() {
		t.Fatalf("config.Set: %v", diags)
	}

	resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint_permissions",
		PriorState:       blueprintPermissionsDynamic(t, typ, state.Raw),
		ProposedNewState: blueprintPermissionsDynamic(t, typ, config.Raw),
		Config:           blueprintPermissionsDynamic(t, typ, config.Raw),
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	blueprintPermissionsFailOnProtoErrors(t, resp.Diagnostics)
	plannedRaw, err := resp.PlannedState.Unmarshal(typ)
	if err != nil {
		t.Fatalf("unmarshal planned state: %v", err)
	}
	var planned blueprintPermissionsModel
	if diags := (tfsdk.Plan{Schema: base.Schema, Raw: plannedRaw}).Get(ctx, &planned); diags.HasError() {
		t.Fatalf("planned.Get: %v", diags)
	}
	var read blueprintPermissionsPolicyAssigneeModel
	if diags := planned.Entities.Read.As(ctx, &read, basetypes.ObjectAsOptions{}); diags.HasError() {
		t.Fatalf("read.As: %v", diags)
	}
	if !read.OwnedByTeam.IsUnknown() {
		t.Fatalf("an unset read.owned_by_team must stay unknown in the plan (Port decides it), got %s", read.OwnedByTeam)
	}

	for name, tc := range map[string]struct {
		prior *blueprintPermissionsEntitiesModel
		want  bool
	}{
		"no prior state":    {prior: nil, want: false},
		"prior Port true":   {prior: &blueprintPermissionsEntitiesModel{Read: stored}, want: true},
		"prior read absent": {prior: &blueprintPermissionsEntitiesModel{Read: types.ObjectNull(blueprintPermissionsReadAttrTypes())}, want: false},
	} {
		body, diags := expandBlueprintPermissions(ctx, planned.Entities, tc.prior, blueprintPermissionsOwnedKeys{}, true)
		if diags.HasError() {
			t.Fatalf("%s: expand: %v", name, diags)
		}
		if got := body.Entities.Read.OwnedByTeam; got != tc.want {
			t.Fatalf("%s: unset read.owned_by_team sent as %v, want %v", name, got, tc.want)
		}
	}
}

type blueprintPermissionsFakePrivate map[string][]byte

func (f blueprintPermissionsFakePrivate) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return f[key], nil
}

func (f blueprintPermissionsFakePrivate) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	f[key] = value
	return nil
}

// TestBlueprintPermissionsRepro_foreignMapKeysNeverOwned guards Review R3: a map key another tool sets in
// Port is adopted by import only, never stored by a refresh or a write, and never named in a request unless an earlier
// write of this resource recorded it as owned (private state).
func TestBlueprintPermissionsRepro_foreignMapKeysNeverOwned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	admin := blueprintPermissionsTestAssignee("Admin")
	document := &portclient.BlueprintPermissionsDocument{Entities: portclient.BlueprintPermissionsEntitiesDocument{
		Register:         &admin,
		Unregister:       &admin,
		Update:           &admin,
		UpdateProperties: map[string]portclient.BlueprintPermissionsAssignee{"mine": admin, "foreign": admin},
		UpdateRelations:  map[string]portclient.BlueprintPermissionsAssignee{"foreign_relation": admin},
	}}

	state := &blueprintPermissionsEntitiesModel{
		UpdateProperties: map[string]blueprintPermissionsAssigneeModel{"mine": *blueprintPermissionsAssigneeFixture("Admin")},
	}
	refreshed, diags := flattenBlueprintPermissions(ctx, "bp", document, state)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if _, ok := refreshed.Entities.UpdateProperties["foreign"]; ok || len(refreshed.Entities.UpdateProperties) != 1 {
		t.Fatalf("a refresh must store only the keys already in state: %v", refreshed.Entities.UpdateProperties)
	}
	if refreshed.Entities.UpdateRelations != nil {
		t.Fatalf("a foreign relation key must not enter state: %v", refreshed.Entities.UpdateRelations)
	}

	imported, diags := flattenBlueprintPermissions(ctx, "bp", document, nil)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if len(imported.Entities.UpdateProperties) != 2 {
		t.Fatalf("import adopts the non-empty entries so import verify matches: %v", imported.Entities.UpdateProperties)
	}

	store := blueprintPermissionsFakePrivate{}
	plan := &blueprintPermissionsEntitiesModel{
		Read:             types.ObjectNull(blueprintPermissionsReadAttrTypes()),
		UpdateProperties: map[string]blueprintPermissionsAssigneeModel{"mine": *blueprintPermissionsAssigneeFixture("Admin")},
	}
	if diags := saveBlueprintPermissionsOwnedKeys(ctx, store, blueprintPermissionsOwnedKeysOf(plan)); diags.HasError() {
		t.Fatalf("save: %v", diags)
	}
	owned, diags := loadBlueprintPermissionsOwnedKeys(ctx, store)
	if diags.HasError() || len(owned.UpdateProperties) != 1 || owned.UpdateProperties[0] != "mine" || len(owned.UpdateRelations) != 0 {
		t.Fatalf("owned keys must round-trip through private state: %+v %v", owned, diags)
	}

	removed := &blueprintPermissionsEntitiesModel{Read: types.ObjectNull(blueprintPermissionsReadAttrTypes())}
	body, diags := expandBlueprintPermissions(ctx, removed, nil, owned, false)
	if diags.HasError() {
		t.Fatalf("expand: %v", diags)
	}
	if _, ok := body.Entities.UpdateProperties["mine"]; !ok {
		t.Fatalf("an owned key that left the configuration must be reset: %v", body.Entities.UpdateProperties)
	}
	for key := range body.Entities.UpdateProperties {
		if key == "foreign" {
			t.Fatalf("a key this resource never wrote must not be sent: %v", body.Entities.UpdateProperties)
		}
	}
	if len(body.Entities.UpdateRelations) != 0 {
		t.Fatalf("a foreign relation key must not be sent: %v", body.Entities.UpdateRelations)
	}

	afterWrite, diags := flattenBlueprintPermissions(ctx, "bp", document, removed)
	if diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	if afterWrite.Entities.UpdateProperties != nil || afterWrite.Entities.UpdateRelations != nil {
		t.Fatalf("state after a write must hold only the plan's keys: %v %v", afterWrite.Entities.UpdateProperties, afterWrite.Entities.UpdateRelations)
	}
}
