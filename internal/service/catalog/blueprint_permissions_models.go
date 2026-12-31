// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// blueprintPermissionsAssigneeModel is an assignee block without a policy (property, relation and metadata keys).
type blueprintPermissionsAssigneeModel struct {
	Users       types.Set  `tfsdk:"users"`
	Roles       types.Set  `tfsdk:"roles"`
	Teams       types.Set  `tfsdk:"teams"`
	OwnedByTeam types.Bool `tfsdk:"owned_by_team"`
}

// blueprintPermissionsPolicyAssigneeModel is an assignee block that may carry a policy.
type blueprintPermissionsPolicyAssigneeModel struct {
	Users       types.Set            `tfsdk:"users"`
	Roles       types.Set            `tfsdk:"roles"`
	Teams       types.Set            `tfsdk:"teams"`
	OwnedByTeam types.Bool           `tfsdk:"owned_by_team"`
	Policy      jsontypes.Normalized `tfsdk:"policy"`
}

type blueprintPermissionsMetadataModel struct {
	Icon       *blueprintPermissionsAssigneeModel `tfsdk:"icon"`
	Title      *blueprintPermissionsAssigneeModel `tfsdk:"title"`
	Team       *blueprintPermissionsAssigneeModel `tfsdk:"team"`
	Identifier *blueprintPermissionsAssigneeModel `tfsdk:"identifier"`
}

// blueprintPermissionsEntitiesModel keeps read as a types.Object: it is Optional + Computed, so the plan can
// hold it unknown, which a pointer model cannot represent.
type blueprintPermissionsEntitiesModel struct {
	Read                     types.Object                                 `tfsdk:"read"`
	Register                 *blueprintPermissionsPolicyAssigneeModel     `tfsdk:"register"`
	Unregister               *blueprintPermissionsPolicyAssigneeModel     `tfsdk:"unregister"`
	Update                   *blueprintPermissionsPolicyAssigneeModel     `tfsdk:"update"`
	UpdateMetadataProperties *blueprintPermissionsMetadataModel           `tfsdk:"update_metadata_properties"`
	UpdateProperties         map[string]blueprintPermissionsAssigneeModel `tfsdk:"update_properties"`
	UpdateRelations          map[string]blueprintPermissionsAssigneeModel `tfsdk:"update_relations"`
}

// blueprintPermissionsModel is shared by the resource and the data source.
type blueprintPermissionsModel struct {
	BlueprintIdentifier types.String                       `tfsdk:"blueprint_identifier"`
	Entities            *blueprintPermissionsEntitiesModel `tfsdk:"entities"`
}

type blueprintPermissionsIdentityModel struct {
	BlueprintIdentifier types.String `tfsdk:"blueprint_identifier"`
}

func blueprintPermissionsReadAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"users":         types.SetType{ElemType: types.StringType},
		"roles":         types.SetType{ElemType: types.StringType},
		"teams":         types.SetType{ElemType: types.StringType},
		"owned_by_team": types.BoolType,
		"policy":        jsontypes.NormalizedType{},
	}
}
