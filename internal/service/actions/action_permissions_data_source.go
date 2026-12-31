// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*actionPermissionsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*actionPermissionsDataSource)(nil)
)

type actionPermissionsDataSource struct {
	client *portclient.Client
}

// NewActionPermissionsDataSource returns the port_action_permissions data source.
func NewActionPermissionsDataSource() datasource.DataSource { return &actionPermissionsDataSource{} }

func actionPermissionsDataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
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

func (d *actionPermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_action_permissions"
}

func (d *actionPermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = actionPermissionsDataSourceSchema()
}

func (d *actionPermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = actionPermissionsDataSourceClient(req, resp)
}

func (d *actionPermissionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading action permissions.")
		return
	}
	var identifier types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("action_identifier"), &identifier)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := identifier.ValueString()
	permissions, err := d.client.GetActionPermissions(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("action_identifier"), "Action not found",
			fmt.Sprintf("Port has no action %q, or the action is not visible to this provider's credentials.", id))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading port_action_permissions ("+id+")", fmt.Sprintf("Action %q: %s", id, err))
		return
	}
	// The data source returns every key, through the same flatten as the resource.
	execute, approve := flattenActionPermissions(permissions, actionPermissionsAllKeys())
	state := actionPermissionsDataSourceModel{ActionIdentifier: identifier}
	if execute != nil {
		state.Execute = *execute
	}
	if approve != nil {
		state.Approve = *approve
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
