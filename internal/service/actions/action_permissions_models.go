// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// actionPermissionsExecuteModel is the execute object of the resource. A key that is not configured is null.
type actionPermissionsExecuteModel struct {
	Users       types.Set            `tfsdk:"users"`
	Roles       types.Set            `tfsdk:"roles"`
	Teams       types.Set            `tfsdk:"teams"`
	OwnedByTeam types.Bool           `tfsdk:"owned_by_team"`
	Policy      jsontypes.Normalized `tfsdk:"policy"`
}

// actionPermissionsApproveModel is the approve object of the resource. It has no owned_by_team.
type actionPermissionsApproveModel struct {
	Users  types.Set            `tfsdk:"users"`
	Roles  types.Set            `tfsdk:"roles"`
	Teams  types.Set            `tfsdk:"teams"`
	Policy jsontypes.Normalized `tfsdk:"policy"`
}

// actionPermissionsResourceModel is the port_action_permissions resource. An object that is not configured is
// nil, which the framework stores as null.
type actionPermissionsResourceModel struct {
	ID               types.String                   `tfsdk:"id"`
	ActionIdentifier types.String                   `tfsdk:"action_identifier"`
	Execute          *actionPermissionsExecuteModel `tfsdk:"execute"`
	Approve          *actionPermissionsApproveModel `tfsdk:"approve"`
}

// actionPermissionsDataSourceModel is the port_action_permissions data source: both objects and every key are
// always known.
type actionPermissionsDataSourceModel struct {
	ActionIdentifier types.String                  `tfsdk:"action_identifier"`
	Execute          actionPermissionsExecuteModel `tfsdk:"execute"`
	Approve          actionPermissionsApproveModel `tfsdk:"approve"`
}
