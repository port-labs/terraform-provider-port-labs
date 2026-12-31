// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ datasource.DataSource              = (*entityDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*entityDataSource)(nil)
)

func init() {
	framework.RegisterDataSource("port_entity", NewEntityDataSource)
}

// NewEntityDataSource returns the port_entity data source.
func NewEntityDataSource() datasource.DataSource { return &entityDataSource{} }

type entityDataSource struct {
	client *portclient.Client
}

func (d *entityDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entity"
}

func (d *entityDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = entityDataSourceSchema()
}

func (d *entityDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = entityProviderClient(req.ProviderData, &resp.Diagnostics)
}

func (d *entityDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with client_id and client_secret or a token before reading entities.")
		return
	}
	var config entityDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint, identifier := config.Blueprint.ValueString(), config.Identifier.ValueString()

	got, err := d.client.GetEntity(ctx, blueprint, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError("port_entity not found", fmt.Sprintf("Entity %q was not found in blueprint %q. %s", identifier, blueprint, err))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_entity %s/%s", blueprint, identifier), err.Error())
		return
	}
	if got.Identifier != identifier {
		resp.Diagnostics.AddError("port_entity is not exactly one entity",
			fmt.Sprintf("Port returned entity %q when %q in blueprint %q was requested.", got.Identifier, identifier, blueprint))
		return
	}
	state, diags := entityDataModelOf(ctx, blueprint, flattenEntity(got))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
