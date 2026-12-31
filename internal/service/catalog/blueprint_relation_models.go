// SPDX-License-Identifier: MPL-2.0

package catalog

import "github.com/hashicorp/terraform-plugin-framework/types"

type blueprintRelationResourceModel struct {
	Blueprint   types.String `tfsdk:"blueprint"`
	Description types.String `tfsdk:"description"`
	Force       types.Bool   `tfsdk:"force"`
	Identifier  types.String `tfsdk:"identifier"`
	Many        types.Bool   `tfsdk:"many"`
	Required    types.Bool   `tfsdk:"required"`
	Target      types.String `tfsdk:"target"`
	Title       types.String `tfsdk:"title"`
}

type blueprintRelationDataSourceModel struct {
	Blueprint   types.String `tfsdk:"blueprint"`
	Description types.String `tfsdk:"description"`
	Identifier  types.String `tfsdk:"identifier"`
	Many        types.Bool   `tfsdk:"many"`
	Required    types.Bool   `tfsdk:"required"`
	Target      types.String `tfsdk:"target"`
	Title       types.String `tfsdk:"title"`
}

type blueprintRelationIdentityModel struct {
	Blueprint  types.String `tfsdk:"blueprint"`
	Identifier types.String `tfsdk:"identifier"`
}
