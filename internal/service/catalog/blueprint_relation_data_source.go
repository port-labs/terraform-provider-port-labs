// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ datasource.DataSource              = (*blueprintRelationDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*blueprintRelationDataSource)(nil)
)

func init() {
	framework.RegisterDataSource("port_blueprint_relation", NewBlueprintRelationDataSource)
}

// NewBlueprintRelationDataSource returns the port_blueprint_relation data source.
func NewBlueprintRelationDataSource() datasource.DataSource {
	return &blueprintRelationDataSource{}
}

type blueprintRelationDataSource struct {
	client *portclient.Client
}

func (d *blueprintRelationDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint_relation"
}

func (d *blueprintRelationDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = blueprintRelationDataSourceSchema()
}

func (d *blueprintRelationDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = framework.DataSourceClient(req, resp)
}

// Read looks the relation up by blueprint and identifier. A relation key is unique within a blueprint, so a
// second match is impossible; zero matches (missing blueprint or missing key) is an error.
func (d *blueprintRelationDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading blueprint relations.")
		return
	}

	var config blueprintRelationDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	summary := blueprintRelationSummary("Reading data source", config.Blueprint, config.Identifier)
	relation, err := d.client.GetBlueprintRelation(ctx, config.Blueprint.ValueString(), config.Identifier.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}

	state := blueprintRelationValuesFrom(relation).dataSourceModel(config.Blueprint, config.Identifier)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
