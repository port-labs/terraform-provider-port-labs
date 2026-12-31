// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type blueprintResourceModel struct {
	AllowPropertyTypeChange types.Bool           `tfsdk:"allow_property_type_change"`
	CalculationProperties   jsontypes.Normalized `tfsdk:"calculation_properties"`
	ChangelogDestination    jsontypes.Normalized `tfsdk:"changelog_destination"`
	CreateCatalogPage       types.Bool           `tfsdk:"create_catalog_page"`
	CreatedAt               timetypes.RFC3339    `tfsdk:"created_at"`
	CreatedBy               types.String         `tfsdk:"created_by"`
	Description             types.String         `tfsdk:"description"`
	Force                   types.Bool           `tfsdk:"force"`
	Icon                    types.String         `tfsdk:"icon"`
	Identifier              types.String         `tfsdk:"identifier"`
	IncludeInGlobalSearch   types.Bool           `tfsdk:"include_in_global_search"`
	MirrorProperties        jsontypes.Normalized `tfsdk:"mirror_properties"`
	Ownership               jsontypes.Normalized `tfsdk:"ownership"`
	Relations               jsontypes.Normalized `tfsdk:"relations"`
	Schema                  jsontypes.Normalized `tfsdk:"schema"`
	Title                   types.String         `tfsdk:"title"`
	UpdatedAt               timetypes.RFC3339    `tfsdk:"updated_at"`
	UpdatedBy               types.String         `tfsdk:"updated_by"`
}

type blueprintDataSourceModel struct {
	AggregationProperties jsontypes.Normalized `tfsdk:"aggregation_properties"`
	CalculationProperties jsontypes.Normalized `tfsdk:"calculation_properties"`
	ChangelogDestination  jsontypes.Normalized `tfsdk:"changelog_destination"`
	CreatedAt             timetypes.RFC3339    `tfsdk:"created_at"`
	CreatedBy             types.String         `tfsdk:"created_by"`
	Description           types.String         `tfsdk:"description"`
	Icon                  types.String         `tfsdk:"icon"`
	Identifier            types.String         `tfsdk:"identifier"`
	IncludeInGlobalSearch types.Bool           `tfsdk:"include_in_global_search"`
	MirrorProperties      jsontypes.Normalized `tfsdk:"mirror_properties"`
	Ownership             jsontypes.Normalized `tfsdk:"ownership"`
	Relations             jsontypes.Normalized `tfsdk:"relations"`
	Schema                jsontypes.Normalized `tfsdk:"schema"`
	Title                 types.String         `tfsdk:"title"`
	UpdatedAt             timetypes.RFC3339    `tfsdk:"updated_at"`
	UpdatedBy             types.String         `tfsdk:"updated_by"`
}

type blueprintIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}
