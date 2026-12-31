// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*mcpServerDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*mcpServerDataSource)(nil)
)

// NewMcpServerDataSource returns the port_mcp_server data source.
func NewMcpServerDataSource() datasource.DataSource {
	return &mcpServerDataSource{}
}

type mcpServerDataSource struct {
	client *portclient.Client
}

func (d *mcpServerDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mcp_server"
}

func (d *mcpServerDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = mcpServerDataSourceSchema()
}

func (d *mcpServerDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	switch v := req.ProviderData.(type) {
	case nil:
		return
	case *providermeta.Meta:
		d.client = v.PortClient
	case *portclient.Client:
		d.client = v
	default:
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData))
	}
}

func (d *mcpServerDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config mcpServerDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with Port credentials before reading MCP servers.")
		return
	}

	identifier := config.Identifier.ValueString()
	entity, err := d.client.GetMCPServer(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_mcp_server data source (%s)", identifier),
			fmt.Sprintf("The MCP server %q was not found in Port.", identifier))
		return
	}
	if err != nil {
		mcpServerAddError(&resp.Diagnostics, fmt.Sprintf("Reading port_mcp_server data source (%s)", identifier), err, nil)
		return
	}

	var flat mcpServerModel
	resp.Diagnostics.Append(flattenMcpServer(ctx, entity, &flat)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := mcpServerDataSourceFromModel(&flat)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
