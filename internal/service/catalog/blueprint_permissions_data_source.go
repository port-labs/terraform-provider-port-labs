// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ datasource.DataSource              = (*blueprintPermissionsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*blueprintPermissionsDataSource)(nil)
)

func NewBlueprintPermissionsDataSource() datasource.DataSource {
	return &blueprintPermissionsDataSource{}
}

type blueprintPermissionsDataSource struct {
	client *portclient.Client
}

func (d *blueprintPermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint_permissions"
}

func (d *blueprintPermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = blueprintPermissionsDataSourceSchema()
}

func (d *blueprintPermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, err := blueprintPermissionsClientFromProviderData(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Unexpected provider data", err.Error())
		return
	}
	d.client = client
}

// Read returns the permissions of one blueprint. Port keeps exactly one permissions object per blueprint, so the
// only no-match case is a missing blueprint, which is an error; several matches cannot occur.
func (d *blueprintPermissionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading blueprint permissions.")
		return
	}
	var config blueprintPermissionsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := config.BlueprintIdentifier.ValueString()

	document, err := d.client.GetBlueprintPermissions(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("blueprint_identifier"),
			fmt.Sprintf("Reading port_blueprint_permissions data source (%s)", id),
			fmt.Sprintf("No blueprint %q was found, so it has no permissions to read.", id))
		return
	}
	if err != nil {
		addBlueprintPermissionsAPIError(&resp.Diagnostics, fmt.Sprintf("Reading port_blueprint_permissions data source (%s)", id), err)
		return
	}

	flattened, diags := flattenBlueprintPermissions(ctx, id, document, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &flattened)...)
}
