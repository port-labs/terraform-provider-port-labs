// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*blueprintDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*blueprintDataSource)(nil)
)

// NewBlueprintDataSource returns the port_blueprint data source. It reads exactly one blueprint by identifier:
// a blueprint that does not exist, or a response that is not one blueprint, is an error.
func NewBlueprintDataSource() datasource.DataSource {
	return &blueprintDataSource{}
}

type blueprintDataSource struct {
	client *portclient.Client
}

func (d *blueprintDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint"
}

func (d *blueprintDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = blueprintDataSourceSchema()
}

func (d *blueprintDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client = blueprintDataSourceClient(req, resp)
}

func (d *blueprintDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading blueprints.")
		return
	}
	var config blueprintDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := config.Identifier.ValueString()
	record, err := d.client.GetBlueprintRecord(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("identifier"), "Blueprint not found",
			fmt.Sprintf("No blueprint with identifier %q exists in Port.", identifier))
		return
	}
	if err != nil {
		blueprintWriteDiagnostics(&resp.Diagnostics, blueprintSummary("Reading", identifier), err, "")
		return
	}

	values, diags := flattenBlueprint(record, blueprintOwnership{}, blueprintNullReference())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := blueprintDataSourceModelOf(values)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func blueprintDataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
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
