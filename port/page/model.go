package page

import "github.com/hashicorp/terraform-plugin-framework/types"

type PageModel struct {
	ID                    types.String `tfsdk:"id"`
	Identifier            types.String `tfsdk:"identifier"`
	Title                 types.String `tfsdk:"title"`
	Type                  types.String `tfsdk:"type"`
	Parent                types.String `tfsdk:"parent"`
	After                 types.String `tfsdk:"after"`
	Icon                  types.String `tfsdk:"icon"`
	Locked                types.Bool   `tfsdk:"locked"`
	Blueprint             types.String `tfsdk:"blueprint"`
	Widgets               types.List   `tfsdk:"widgets"`
	PageFilters           types.List   `tfsdk:"page_filters"`
	PageFilterPresets     types.List   `tfsdk:"page_filter_presets"`
	PageDateFilter        types.String `tfsdk:"page_date_filter"`
	DisplayPageDateFilter types.Bool   `tfsdk:"display_page_date_filter"`
	CreatedAt             types.String `tfsdk:"created_at"`
	CreatedBy             types.String `tfsdk:"created_by"`
	UpdatedAt             types.String `tfsdk:"updated_at"`
	UpdatedBy             types.String `tfsdk:"updated_by"`
	Description           types.String `tfsdk:"description"`
}
