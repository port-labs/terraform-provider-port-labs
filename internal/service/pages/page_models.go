// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// pageModel is the resource model. The data source must omit Force when decoding.
type pageModel struct {
	ID                  types.String      `tfsdk:"id"`
	Identifier          types.String      `tfsdk:"identifier"`
	Type                types.String      `tfsdk:"type"`
	Force               types.Bool        `tfsdk:"force"`
	ManagedFields       types.List        `tfsdk:"managed_fields"`
	Blueprint           types.String      `tfsdk:"blueprint"`
	Title               types.String      `tfsdk:"title"`
	Description         types.String      `tfsdk:"description"`
	Icon                types.String      `tfsdk:"icon"`
	Sidebar             types.String      `tfsdk:"sidebar"`
	Parent              types.String      `tfsdk:"parent"`
	After               types.String      `tfsdk:"after"`
	Locked              types.Bool        `tfsdk:"locked"`
	Protected           types.Bool        `tfsdk:"protected"`
	RequiredQueryParams types.List        `tfsdk:"required_query_params"`
	Widgets             types.List        `tfsdk:"widgets"`
	Visibility          types.String      `tfsdk:"visibility"`
	PageFilters         types.List        `tfsdk:"page_filters"`
	PageFilterPresets   types.List        `tfsdk:"page_filter_presets"`
	PageDateFilter      types.String      `tfsdk:"page_date_filter"`
	ShowInSidebar       types.Bool        `tfsdk:"show_in_sidebar"`
	Section             types.String      `tfsdk:"section"`
	Owner               types.String      `tfsdk:"owner"`
	CreatedAt           timetypes.RFC3339 `tfsdk:"created_at"`
	CreatedBy           types.String      `tfsdk:"created_by"`
	UpdatedAt           timetypes.RFC3339 `tfsdk:"updated_at"`
	UpdatedBy           types.String      `tfsdk:"updated_by"`
}
