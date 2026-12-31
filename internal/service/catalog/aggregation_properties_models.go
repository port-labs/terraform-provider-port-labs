// SPDX-License-Identifier: MPL-2.0

package catalog

import "github.com/hashicorp/terraform-plugin-framework/types"

type aggregationPropertiesResourceModel struct {
	Blueprint  types.String `tfsdk:"blueprint"`
	Force      types.Bool   `tfsdk:"force"`
	Properties types.Map    `tfsdk:"properties"`
}

type aggregationPropertiesDataSourceModel struct {
	Blueprint  types.String `tfsdk:"blueprint"`
	Properties types.Map    `tfsdk:"properties"`
}

type aggregationPropertiesIdentityModel struct {
	Blueprint types.String `tfsdk:"blueprint"`
}
