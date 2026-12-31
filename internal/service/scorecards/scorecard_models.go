// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type scorecardModel struct {
	Blueprint  types.String         `tfsdk:"blueprint"`
	Identifier types.String         `tfsdk:"identifier"`
	Title      types.String         `tfsdk:"title"`
	Rules      types.List           `tfsdk:"rules"`
	Filter     types.Object         `tfsdk:"filter"`
	Levels     types.List           `tfsdk:"levels"`
	Properties jsontypes.Normalized `tfsdk:"properties"`
	Relations  jsontypes.Normalized `tfsdk:"relations"`
	CreatedAt  timetypes.RFC3339    `tfsdk:"created_at"`
	CreatedBy  types.String         `tfsdk:"created_by"`
	UpdatedAt  timetypes.RFC3339    `tfsdk:"updated_at"`
	UpdatedBy  types.String         `tfsdk:"updated_by"`
}

type scorecardIdentityModel struct {
	Blueprint  types.String `tfsdk:"blueprint"`
	Identifier types.String `tfsdk:"identifier"`
}

type scorecardRuleModel struct {
	Identifier  types.String         `tfsdk:"identifier"`
	Title       types.String         `tfsdk:"title"`
	Description types.String         `tfsdk:"description"`
	Level       types.String         `tfsdk:"level"`
	Query       types.Object         `tfsdk:"query"`
	Properties  jsontypes.Normalized `tfsdk:"properties"`
	Relations   jsontypes.Normalized `tfsdk:"relations"`
}

type scorecardQueryModel struct {
	Combinator types.String `tfsdk:"combinator"`
	Conditions types.List   `tfsdk:"conditions"`
}

type scorecardLevelModel struct {
	Title types.String `tfsdk:"title"`
	Color types.String `tfsdk:"color"`
}
