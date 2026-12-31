// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*folderDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*folderDataSource)(nil)
)

// NewFolderDataSource returns the port_folder data source.
func NewFolderDataSource() datasource.DataSource {
	return &folderDataSource{}
}

func init() {
	framework.RegisterDataSource("port_folder", NewFolderDataSource)
}

func folderDataSourceConfigureClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
	if req.ProviderData == nil {
		return nil
	}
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

type folderDataSource struct {
	client *portclient.Client
}

func (d *folderDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_folder"
}

func (d *folderDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = folderDataSourceSchema()
}

func (d *folderDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = folderDataSourceConfigureClient(req, resp)
}

func (d *folderDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config folderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with Port credentials before reading folders.")
		return
	}

	sidebar := folderSidebarValue(config.Sidebar)
	identifier := config.Identifier.ValueString()
	folder, err := d.client.GetFolder(ctx, sidebar, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_folder data source (%s)", identifier),
			fmt.Sprintf("folder %q not found in sidebar %q", identifier, sidebar))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_folder data source (%s)", identifier), err.Error())
		return
	}

	state := flattenFolder(folder, sidebar, config.After, true)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
