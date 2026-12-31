// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*integrationDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*integrationDataSource)(nil)
)

type integrationDataSource struct {
	client *portclient.Client
}

// NewIntegrationDataSource returns the port_integration data source.
func NewIntegrationDataSource() datasource.DataSource { return &integrationDataSource{} }

func init() { framework.RegisterDataSource("port_integration", NewIntegrationDataSource) }

// integrationDataSourceClient is the data source's own client helper (the folder one belongs to port_folder).
func integrationDataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
	if req.ProviderData == nil {
		return nil
	}
	switch v := req.ProviderData.(type) {
	case *providermeta.Meta:
		return v.PortClient
	case *portclient.Client:
		return v
	default:
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData))
		return nil
	}
}

func (d *integrationDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

func (d *integrationDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = integrationDataSourceSchema()
}

func (d *integrationDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = integrationDataSourceClient(req, resp)
}

// Read looks the integration up by installation_id. It never writes and never waits: a missing integration is an
// error, never an empty result.
func (d *integrationDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading integrations: the provider is not configured.")
		return
	}
	var config integrationDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := config.InstallationID.ValueString()
	integration, err := d.client.GetIntegration(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("installation_id"), "Integration not found",
			fmt.Sprintf("Port has no integration %q, or the credentials of the provider cannot read it (reading an integration needs the moderator or admin role).", id))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading integration", fmt.Sprintf("Integration %q: %s", id, err))
		return
	}
	state := flattenIntegrationDataSource(integration)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
