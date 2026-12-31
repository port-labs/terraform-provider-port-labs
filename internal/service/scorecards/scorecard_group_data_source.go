// SPDX-License-Identifier: MPL-2.0

package scorecards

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
	_ datasource.DataSource              = (*scorecardGroupDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*scorecardGroupDataSource)(nil)
)

func NewScorecardGroupDataSource() datasource.DataSource {
	return &scorecardGroupDataSource{}
}

func init() {
	framework.RegisterDataSource("port_scorecard_group", NewScorecardGroupDataSource)
}

type scorecardGroupDataSource struct {
	client *portclient.Client
}

func scorecardGroupDataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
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

func (d *scorecardGroupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scorecard_group"
}

func (d *scorecardGroupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = scorecardGroupDataSourceSchema()
}

func (d *scorecardGroupDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = scorecardGroupDataSourceClient(req, resp)
}

func (d *scorecardGroupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with credentials before reading scorecard groups: provider not configured.")
		return
	}
	var config scorecardGroupDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := config.Identifier.ValueString()

	result, err := d.client.GetScorecardGroup(ctx, identifier)
	if err == nil && result.Group == nil {
		err = portclient.ErrNotFound
		if !result.Disbanded {
			err = portclient.ErrScorecardGroupUnusableBody
		}
	}
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError("Scorecard group not found", fmt.Sprintf("Port has no scorecard group with the identifier %q.", identifier))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading scorecard group %q failed", identifier), err.Error())
		return
	}

	projected, diags := projectScorecardGroup(ctx, flattenScorecardGroup(result.Group), nil, scorecardGroupProjectAll, false)
	resp.Diagnostics.Append(diags...)
	if diags.HasError() {
		return
	}
	projected.Identifier = config.Identifier
	state := scorecardGroupDataSourceModelFrom(projected)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
