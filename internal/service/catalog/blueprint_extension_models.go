// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// blueprintExtensionModel is the state of the port_blueprint_extension resource.
type blueprintExtensionModel struct {
	Identifier            types.String         `tfsdk:"identifier"`
	Properties            jsontypes.Normalized `tfsdk:"properties"`
	RequiredProperties    types.Set            `tfsdk:"required_properties"`
	Relations             jsontypes.Normalized `tfsdk:"relations"`
	MirrorProperties      jsontypes.Normalized `tfsdk:"mirror_properties"`
	CalculationProperties jsontypes.Normalized `tfsdk:"calculation_properties"`
	IncludeInGlobalSearch types.Bool           `tfsdk:"include_in_global_search"`
	Force                 types.Bool           `tfsdk:"force"`
}

// anyUnknown reports whether a managed attribute is not known yet, as when it references another resource.
func (m *blueprintExtensionModel) anyUnknown() bool {
	return m.Properties.IsUnknown() || m.RequiredProperties.IsUnknown() || m.Relations.IsUnknown() ||
		m.MirrorProperties.IsUnknown() || m.CalculationProperties.IsUnknown() || m.IncludeInGlobalSearch.IsUnknown()
}

// blueprintExtensionDataSourceModel is the result of the port_blueprint_extension data source.
type blueprintExtensionDataSourceModel struct {
	Identifier            types.String         `tfsdk:"identifier"`
	Properties            jsontypes.Normalized `tfsdk:"properties"`
	RequiredProperties    types.Set            `tfsdk:"required_properties"`
	Relations             jsontypes.Normalized `tfsdk:"relations"`
	MirrorProperties      jsontypes.Normalized `tfsdk:"mirror_properties"`
	CalculationProperties jsontypes.Normalized `tfsdk:"calculation_properties"`
	IncludeInGlobalSearch types.Bool           `tfsdk:"include_in_global_search"`
}

type blueprintExtensionIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}
