// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var _ datasource.DataSource = (*pageDataSource)(nil)
var _ datasource.DataSourceWithConfigure = (*pageDataSource)(nil)

func NewPageDataSource() datasource.DataSource {
	return &pageDataSource{}
}

func init() {
	framework.RegisterDataSource("port_page", NewPageDataSource)
}

type pageDataSource struct {
	client *portclient.Client
}

// The resource-only force attribute is not part of the data source schema.
type pageDataSourceModel struct {
	ID                  types.String      `tfsdk:"id"`
	Identifier          types.String      `tfsdk:"identifier"`
	Type                types.String      `tfsdk:"type"`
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

func (d *pageDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_page"
}

func (d *pageDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = pageDataSourceSchema()
}

func (d *pageDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = framework.DataSourceClient(req, resp)
}

func (d *pageDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading pages.")
		return
	}

	var identifier types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("identifier"), &identifier)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if identifier.IsNull() || identifier.IsUnknown() || identifier.ValueString() == "" {
		resp.Diagnostics.AddError("Invalid page identifier", "A known, non-empty page identifier is required.")
		return
	}

	id := identifier.ValueString()
	page, err := d.client.GetPage(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(
			fmt.Sprintf("Reading port_page data source (%s)", id),
			fmt.Sprintf("No page found with identifier %q.", id),
		)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_page data source (%s)", id), err.Error())
		return
	}
	returnedID, ok := page["identifier"].(string)
	if !ok || returnedID != id {
		resp.Diagnostics.AddError(
			fmt.Sprintf("Reading port_page data source (%s)", id),
			fmt.Sprintf("Port returned a page with an invalid or mismatched identifier: expected %q, got %v.", id, page["identifier"]),
		)
		return
	}

	pageState, diags := flattenPageDataSource(ctx, page, pageModel{Identifier: identifier})
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := pageDataSourceModel{
		ID:                  pageState.ID,
		Identifier:          pageState.Identifier,
		Type:                pageState.Type,
		Blueprint:           pageState.Blueprint,
		Title:               pageState.Title,
		Description:         pageState.Description,
		Icon:                pageState.Icon,
		Sidebar:             pageState.Sidebar,
		Parent:              pageState.Parent,
		After:               pageState.After,
		Locked:              pageState.Locked,
		Protected:           pageState.Protected,
		RequiredQueryParams: pageState.RequiredQueryParams,
		Widgets:             pageState.Widgets,
		Visibility:          pageState.Visibility,
		PageFilters:         pageState.PageFilters,
		PageFilterPresets:   pageState.PageFilterPresets,
		PageDateFilter:      pageState.PageDateFilter,
		ShowInSidebar:       pageState.ShowInSidebar,
		Section:             pageState.Section,
		Owner:               pageState.Owner,
		CreatedAt:           pageState.CreatedAt,
		CreatedBy:           pageState.CreatedBy,
		UpdatedAt:           pageState.UpdatedAt,
		UpdatedBy:           pageState.UpdatedBy,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
