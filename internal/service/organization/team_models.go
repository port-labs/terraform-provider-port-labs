// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// teamModel is shared by the port_team resource and data source. The list resource sets the same attributes.
type teamModel struct {
	Name         types.String      `tfsdk:"name"`
	Description  types.String      `tfsdk:"description"`
	Users        types.Set         `tfsdk:"users"`
	ProviderName types.String      `tfsdk:"provider_name"`
	CreatedAt    timetypes.RFC3339 `tfsdk:"created_at"`
	UpdatedAt    timetypes.RFC3339 `tfsdk:"updated_at"`
}

// teamIdentityModel is the resource identity: the team name.
type teamIdentityModel struct {
	Name types.String `tfsdk:"name"`
}
