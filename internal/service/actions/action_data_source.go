// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ datasource.DataSource              = (*actionDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*actionDataSource)(nil)
)

// NewActionDataSource returns the singular data.port_action data source.
func NewActionDataSource() datasource.DataSource {
	return &actionDataSource{}
}

type actionDataSource struct {
	client *portclient.Client
}

func (d *actionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_action"
}

func (d *actionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = actionDataSourceSchema()
}

func (d *actionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = framework.DataSourceClient(req, resp)
}

// Read looks the action up by its identifier: one call, so there is at most one match. No action is an error, and so is
// a response for a different identifier or one this provider cannot read; the data source never creates or adopts.
func (d *actionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading actions.")
		return
	}
	var config actionDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := config.Identifier.ValueString()
	summary := fmt.Sprintf("Reading port_action data source (%s)", identifier)
	action, err := d.client.GetAction(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("No action with identifier %q exists in Port.", identifier))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	values, err := flattenAction(action, identifier, nil)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}
	config.apply(values)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
