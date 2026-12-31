// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ datasource.DataSource              = (*scorecardDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*scorecardDataSource)(nil)
)

type scorecardDataSource struct{ client *portclient.Client }

func NewScorecardDataSource() datasource.DataSource { return &scorecardDataSource{} }

func init() { framework.RegisterDataSource("port_scorecard", NewScorecardDataSource) }

func (d *scorecardDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scorecard"
}

func (d *scorecardDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = scorecardDataSourceSchema()
}

func (d *scorecardDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = framework.DataSourceClient(req, resp)
}

func (d *scorecardDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading scorecards.")
		return
	}
	var config scorecardModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	card, err := d.client.GetScorecard(ctx, config.Blueprint.ValueString(), config.Identifier.ValueString())
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("identifier"), "Scorecard not found", fmt.Sprintf("Scorecard %q not found in blueprint %q.", config.Identifier.ValueString(), config.Blueprint.ValueString()))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading the scorecard", err.Error())
		return
	}
	state, diags := scorecardFlatten(ctx, card, config.Blueprint, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
