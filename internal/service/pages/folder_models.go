// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// folderModel is the state of the port_folder resource and of the port_folder data source.
type folderModel struct {
	After      types.String `tfsdk:"after"`
	Icon       types.String `tfsdk:"icon"`
	Identifier types.String `tfsdk:"identifier"`
	Parent     types.String `tfsdk:"parent"`
	Sidebar    types.String `tfsdk:"sidebar"`
	Title      types.String `tfsdk:"title"`
}

// folderIdentityModel is the resource identity of port_folder: the sidebar and the folder identifier.
type folderIdentityModel struct {
	Sidebar    types.String `tfsdk:"sidebar"`
	Identifier types.String `tfsdk:"identifier"`
}
