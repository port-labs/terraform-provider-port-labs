// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var blueprintPermissionsMetadataKeys = struct{ Icon, Title, Team, Identifier string }{
	Icon: "$icon", Title: "$title", Team: "$team", Identifier: "$identifier",
}

// ---------------------------------------------------------------------------------------------------- flatten

// flattenBlueprintPermissions is the one flatten shared by Create, Read, Update, Import and the data source.
// prior is the plan or state the value replaces. With a prior, only the `update_properties` and `update_relations`
// keys it names are stored, so a key another tool sets later never enters state; an empty map stays empty when
// it was configured as {} and is null when never configured. Without a prior (import, data source) every entry that
// is not Port's all-empty default is stored.
func flattenBlueprintPermissions(
	ctx context.Context,
	blueprintIdentifier string,
	document *portclient.BlueprintPermissionsDocument,
	prior *blueprintPermissionsEntitiesModel,
) (blueprintPermissionsModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	entities := document.Entities

	read := types.ObjectNull(blueprintPermissionsReadAttrTypes())
	if entities.Read != nil {
		readValue, readDiags := types.ObjectValueFrom(ctx, blueprintPermissionsReadAttrTypes(), flattenBlueprintPermissionsPolicyAssignee(entities.Read))
		diags.Append(readDiags...)
		read = readValue
	}

	model := &blueprintPermissionsEntitiesModel{
		Read:       read,
		Register:   flattenBlueprintPermissionsPolicyAssignee(entities.Register),
		Unregister: flattenBlueprintPermissionsPolicyAssignee(entities.Unregister),
		Update:     flattenBlueprintPermissionsPolicyAssignee(entities.Update),
		UpdateMetadataProperties: &blueprintPermissionsMetadataModel{
			Icon:       flattenBlueprintPermissionsAssignee(blueprintPermissionsLookup(entities.UpdateProperties, blueprintPermissionsMetadataKeys.Icon)),
			Title:      flattenBlueprintPermissionsAssignee(blueprintPermissionsLookup(entities.UpdateProperties, blueprintPermissionsMetadataKeys.Title)),
			Team:       flattenBlueprintPermissionsAssignee(blueprintPermissionsLookup(entities.UpdateProperties, blueprintPermissionsMetadataKeys.Team)),
			Identifier: flattenBlueprintPermissionsAssignee(blueprintPermissionsLookup(entities.UpdateProperties, blueprintPermissionsMetadataKeys.Identifier)),
		},
		UpdateProperties: flattenBlueprintPermissionsAssigneeMap(entities.UpdateProperties, true, prior == nil, blueprintPermissionsPriorMap(prior, false)),
		UpdateRelations:  flattenBlueprintPermissionsAssigneeMap(entities.UpdateRelations, false, prior == nil, blueprintPermissionsPriorMap(prior, true)),
	}
	return blueprintPermissionsModel{
		BlueprintIdentifier: types.StringValue(blueprintIdentifier),
		Entities:            model,
	}, diags
}

func blueprintPermissionsPriorMap(prior *blueprintPermissionsEntitiesModel, relations bool) map[string]blueprintPermissionsAssigneeModel {
	if prior == nil {
		return nil
	}
	if relations {
		return prior.UpdateRelations
	}
	return prior.UpdateProperties
}

func blueprintPermissionsLookup(values map[string]portclient.BlueprintPermissionsAssignee, key string) *portclient.BlueprintPermissionsAssignee {
	value, ok := values[key]
	if !ok {
		return nil
	}
	return &value
}

func flattenBlueprintPermissionsAssigneeMap(
	values map[string]portclient.BlueprintPermissionsAssignee,
	skipMetadata bool,
	adopt bool,
	prior map[string]blueprintPermissionsAssigneeModel,
) map[string]blueprintPermissionsAssigneeModel {
	out := make(map[string]blueprintPermissionsAssigneeModel, len(values))
	for key, value := range values {
		if skipMetadata && strings.HasPrefix(key, "$") {
			continue
		}
		_, declared := prior[key]
		if adopt {
			if blueprintPermissionsAssigneeIsEmpty(value) {
				continue
			}
		} else if !declared {
			continue
		}
		assignee := value
		out[key] = *flattenBlueprintPermissionsAssignee(&assignee)
	}
	if len(out) == 0 {
		if prior != nil {
			return map[string]blueprintPermissionsAssigneeModel{}
		}
		return nil
	}
	return out
}

// blueprintPermissionsAssigneeIsEmpty reports the entry Port adds for every property and relation of the blueprint
// (no users, roles or teams, not owned by team). Such an entry the configuration does not declare is Port's
// default, not drift, so it stays out of state.
func blueprintPermissionsAssigneeIsEmpty(in portclient.BlueprintPermissionsAssignee) bool {
	return len(in.Users) == 0 && len(in.Roles) == 0 && len(in.Teams) == 0 && !in.OwnedByTeam && len(bytes.TrimSpace(in.Policy)) == 0
}

func flattenBlueprintPermissionsAssignee(in *portclient.BlueprintPermissionsAssignee) *blueprintPermissionsAssigneeModel {
	if in == nil {
		in = &portclient.BlueprintPermissionsAssignee{}
	}
	return &blueprintPermissionsAssigneeModel{
		Users:       blueprintPermissionsStringSet(in.Users),
		Roles:       blueprintPermissionsStringSet(in.Roles),
		Teams:       blueprintPermissionsStringSet(in.Teams),
		OwnedByTeam: types.BoolValue(in.OwnedByTeam),
	}
}

func flattenBlueprintPermissionsPolicyAssignee(in *portclient.BlueprintPermissionsAssignee) *blueprintPermissionsPolicyAssigneeModel {
	if in == nil {
		in = &portclient.BlueprintPermissionsAssignee{}
	}
	base := flattenBlueprintPermissionsAssignee(in)
	return &blueprintPermissionsPolicyAssigneeModel{
		Users:       base.Users,
		Roles:       base.Roles,
		Teams:       base.Teams,
		OwnedByTeam: base.OwnedByTeam,
		Policy:      flattenBlueprintPermissionsPolicy(in.Policy),
	}
}

// flattenBlueprintPermissionsPolicy gives null for the empty values Port can send (nothing, null, {}).
func flattenBlueprintPermissionsPolicy(raw json.RawMessage) jsontypes.Normalized {
	trimmed := bytes.TrimSpace(raw)
	switch string(trimmed) {
	case "", "null", "{}":
		return jsontypes.NewNormalizedNull()
	default:
		return jsontypes.NewNormalizedValue(string(trimmed))
	}
}

func blueprintPermissionsStringSet(values []string) types.Set {
	seen := make(map[string]bool, len(values))
	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		elements = append(elements, types.StringValue(value))
	}
	return types.SetValueMust(types.StringType, elements)
}

// ----------------------------------------------------------------------------------------------------- expand

// expandBlueprintPermissions builds the PATCH body from the plan: the complete managed children, with the
// metadata keys merged into updateProperties. `read` is sent only when the configuration sets it (readConfigured):
// an unconfigured `read` carries Port's own value in the plan (UseStateForUnknown) and is not owned.
// owned holds the map keys earlier writes of this resource recorded; the ones that left the configuration are reset.
func expandBlueprintPermissions(ctx context.Context, entities, prior *blueprintPermissionsEntitiesModel, owned blueprintPermissionsOwnedKeys, readConfigured bool) (*portclient.BlueprintPermissionsDocument, diag.Diagnostics) {
	var diags diag.Diagnostics
	if entities == nil {
		diags.AddError("Missing entities", "The `entities` attribute is required.")
		return nil, diags
	}

	body := portclient.BlueprintPermissionsEntitiesDocument{
		Register:         expandBlueprintPermissionsPolicyAssignee(ctx, entities.Register, &diags),
		Unregister:       expandBlueprintPermissionsPolicyAssignee(ctx, entities.Unregister, &diags),
		Update:           expandBlueprintPermissionsPolicyAssignee(ctx, entities.Update, &diags),
		UpdateProperties: map[string]portclient.BlueprintPermissionsAssignee{},
		UpdateRelations:  map[string]portclient.BlueprintPermissionsAssignee{},
	}

	if readConfigured && !entities.Read.IsNull() && !entities.Read.IsUnknown() {
		var read blueprintPermissionsPolicyAssigneeModel
		diags.Append(entities.Read.As(ctx, &read, basetypes.ObjectAsOptions{})...)
		if read.OwnedByTeam.IsUnknown() {
			read.OwnedByTeam = blueprintPermissionsPriorReadOwnedByTeam(ctx, prior)
		}
		body.Read = expandBlueprintPermissionsPolicyAssignee(ctx, &read, &diags)
	}

	if meta := entities.UpdateMetadataProperties; meta != nil {
		for key, assignee := range map[string]*blueprintPermissionsAssigneeModel{
			blueprintPermissionsMetadataKeys.Icon:       meta.Icon,
			blueprintPermissionsMetadataKeys.Title:      meta.Title,
			blueprintPermissionsMetadataKeys.Team:       meta.Team,
			blueprintPermissionsMetadataKeys.Identifier: meta.Identifier,
		} {
			body.UpdateProperties[key] = *expandBlueprintPermissionsAssignee(ctx, assignee, &diags)
		}
	}
	for key, assignee := range entities.UpdateProperties {
		body.UpdateProperties[key] = *expandBlueprintPermissionsAssignee(ctx, &assignee, &diags)
	}
	for key, assignee := range entities.UpdateRelations {
		body.UpdateRelations[key] = *expandBlueprintPermissionsAssignee(ctx, &assignee, &diags)
	}
	resetBlueprintPermissionsRemovedKeys(body.UpdateProperties, owned.UpdateProperties)
	resetBlueprintPermissionsRemovedKeys(body.UpdateRelations, owned.UpdateRelations)
	return &portclient.BlueprintPermissionsDocument{Entities: body}, diags
}

// blueprintPermissionsPriorReadOwnedByTeam is what an unset `read.owned_by_team` sends: the value Port returned last
// time, or false when nothing is stored yet. The plan leaves the flag unknown, so Port's answer is always accepted.
func blueprintPermissionsPriorReadOwnedByTeam(ctx context.Context, prior *blueprintPermissionsEntitiesModel) types.Bool {
	if prior == nil || prior.Read.IsNull() || prior.Read.IsUnknown() {
		return types.BoolValue(false)
	}
	var read blueprintPermissionsPolicyAssigneeModel
	if diags := prior.Read.As(ctx, &read, basetypes.ObjectAsOptions{}); diags.HasError() || read.OwnedByTeam.IsNull() || read.OwnedByTeam.IsUnknown() {
		return types.BoolValue(false)
	}
	return read.OwnedByTeam
}

// resetBlueprintPermissionsRemovedKeys adds an empty entry for every key this resource wrote earlier (owned) and the
// plan no longer declares; a key it never wrote is never named. Port merges updateProperties and updateRelations by key, so `{}` leaves a removed key as it was; the empty
// entry is Port's own default for a property or relation.
func resetBlueprintPermissionsRemovedKeys(body map[string]portclient.BlueprintPermissionsAssignee, owned []string) {
	for _, key := range owned {
		if _, kept := body[key]; !kept {
			body[key] = portclient.BlueprintPermissionsAssignee{Users: []string{}, Roles: []string{}, Teams: []string{}}
		}
	}
}

func expandBlueprintPermissionsAssignee(ctx context.Context, in *blueprintPermissionsAssigneeModel, diags *diag.Diagnostics) *portclient.BlueprintPermissionsAssignee {
	if in == nil {
		return &portclient.BlueprintPermissionsAssignee{Users: []string{}, Roles: []string{}, Teams: []string{}}
	}
	return &portclient.BlueprintPermissionsAssignee{
		Users:       expandBlueprintPermissionsStrings(ctx, in.Users, diags),
		Roles:       expandBlueprintPermissionsStrings(ctx, in.Roles, diags),
		Teams:       expandBlueprintPermissionsStrings(ctx, in.Teams, diags),
		OwnedByTeam: in.OwnedByTeam.ValueBool(),
	}
}

func expandBlueprintPermissionsPolicyAssignee(ctx context.Context, in *blueprintPermissionsPolicyAssigneeModel, diags *diag.Diagnostics) *portclient.BlueprintPermissionsAssignee {
	if in == nil {
		return &portclient.BlueprintPermissionsAssignee{Users: []string{}, Roles: []string{}, Teams: []string{}}
	}
	out := expandBlueprintPermissionsAssignee(ctx, &blueprintPermissionsAssigneeModel{
		Users: in.Users, Roles: in.Roles, Teams: in.Teams, OwnedByTeam: in.OwnedByTeam,
	}, diags)
	if !in.Policy.IsNull() && !in.Policy.IsUnknown() {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(in.Policy.ValueString())); err != nil {
			diags.AddError("Invalid policy", "The policy is not valid JSON: "+err.Error())
		} else {
			out.Policy = json.RawMessage(compact.Bytes())
		}
	}
	return out
}

func expandBlueprintPermissionsStrings(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if set.IsNull() || set.IsUnknown() {
		return out
	}
	diags.Append(set.ElementsAs(ctx, &out, false)...)
	sort.Strings(out)
	return out
}
