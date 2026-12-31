// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*blueprintExtensionDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*blueprintExtensionDataSource)(nil)
)

// NewBlueprintExtensionDataSource returns the port_blueprint_extension data source.
func NewBlueprintExtensionDataSource() datasource.DataSource {
	return &blueprintExtensionDataSource{}
}

type blueprintExtensionDataSource struct {
	client *portclient.Client
}

func (d *blueprintExtensionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint_extension"
}

func (d *blueprintExtensionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = blueprintExtensionDataSourceSchema()
}

func (d *blueprintExtensionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	switch v := req.ProviderData.(type) {
	case *providermeta.Meta:
		d.client = v.PortClient
	case *portclient.Client:
		d.client = v
	default:
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData))
	}
}

// Read looks the blueprint up by its identifier, which is unique: zero matches is an error and several cannot occur.
// The result is the resource's flatten over every key Port does not manage.
func (d *blueprintExtensionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with credentials before reading a blueprint.")
		return
	}
	var config blueprintExtensionDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := config.Identifier.ValueString()

	remote, err := d.client.GetBlueprintExtensionBlueprint(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("identifier"), "Blueprint not found",
			fmt.Sprintf("No blueprint %q exists.", identifier))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading blueprint "+identifier, err.Error())
		return
	}
	structure, err := d.client.GetBlueprintExtensionStructure(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		structure = &portclient.BlueprintExtensionBlueprint{}
	} else if err != nil {
		resp.Diagnostics.AddError("Reading the Port-managed structure of blueprint "+identifier, err.Error())
		return
	}

	flat := flattenBlueprintExtension(blueprintExtensionRemoteDocs(remote), blueprintExtensionRemoteDocs(structure), nil, newBlueprintExtensionDocs())
	attrs, diags := blueprintExtensionAttributesFromDocs(ctx, flat, map[string]jsontypes.Normalized{})
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.apply(attrs)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
