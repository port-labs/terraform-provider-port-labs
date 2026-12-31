// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*pagePermissionsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*pagePermissionsDataSource)(nil)
)

type pagePermissionsDataSource struct {
	client *portclient.Client
}

// NewPagePermissionsDataSource returns the port_page_permissions data source.
func NewPagePermissionsDataSource() datasource.DataSource { return &pagePermissionsDataSource{} }

func init() { framework.RegisterDataSource("port_page_permissions", NewPagePermissionsDataSource) }

func pagePermissionsDataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
	switch v := req.ProviderData.(type) {
	case *providermeta.Meta:
		return v.PortClient
	case *portclient.Client:
		return v
	default:
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData),
		)
		return nil
	}
}

func (d *pagePermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_page_permissions"
}

func (d *pagePermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = pagePermissionsDataSourceSchema()
}

func (d *pagePermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = pagePermissionsDataSourceClient(req, resp)
}

func (d *pagePermissionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading page permissions.")
		return
	}
	var identifier types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("page_identifier"), &identifier)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := identifier.ValueString()
	permissions, err := d.client.GetPagePermissions(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("page_identifier"), "Page not found",
			fmt.Sprintf("Port has no page %q, or the page is not visible to this provider's credentials.", id))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading page permissions", fmt.Sprintf("Page %q: %s", id, err))
		return
	}
	values := flattenPagePermissions(permissions)
	state := pagePermissionsDataSourceModel{
		ID:             identifier,
		PageIdentifier: identifier,
		Read:           pagePermissionsAllScope(values.Read),
		Update:         pagePermissionsAllScope(values.Update),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
