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
	_ datasource.DataSource              = (*aggregationPropertiesDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*aggregationPropertiesDataSource)(nil)
)

func init() {
	framework.RegisterDataSource("port_aggregation_properties", NewAggregationPropertiesDataSource)
}

// NewAggregationPropertiesDataSource returns the port_aggregation_properties data source.
func NewAggregationPropertiesDataSource() datasource.DataSource {
	return &aggregationPropertiesDataSource{}
}

type aggregationPropertiesDataSource struct {
	client *portclient.Client
}

func (d *aggregationPropertiesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_aggregation_properties"
}

func (d *aggregationPropertiesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = aggregationPropertiesDataSourceSchema()
}

func (d *aggregationPropertiesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = framework.DataSourceClient(req, resp)
}

// Read looks the aggregation properties up by blueprint. A blueprint is one object, so a second match is
// impossible; zero matches (no blueprint, or a blueprint without aggregation properties) is an error
// . Every key is read, whoever wrote it, through the same flatten as the resource.
func (d *aggregationPropertiesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading aggregation properties.")
		return
	}
	var config aggregationPropertiesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint := config.Blueprint.ValueString()
	summary := aggregationPropertiesSummary("Reading data source", blueprint)

	stored, err := d.client.GetAggregationProperties(ctx, blueprint)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("Blueprint %q was not found.", blueprint))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	if len(stored) == 0 {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("Blueprint %q has no aggregation properties.", blueprint))
		return
	}

	properties, diags := aggregationPropertiesFlattenKeys(blueprint, stored, aggregationPropertiesStoredKeys(stored), false)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := aggregationPropertiesDataSourceModel{Blueprint: config.Blueprint, Properties: properties}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
