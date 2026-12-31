// SPDX-License-Identifier: MPL-2.0

package organization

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
	_ datasource.DataSource              = (*organizationSecretDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*organizationSecretDataSource)(nil)
)

func NewOrganizationSecretDataSource() datasource.DataSource {
	return &organizationSecretDataSource{}
}

func init() {
	framework.RegisterDataSource("port_organization_secret", NewOrganizationSecretDataSource)
}

type organizationSecretDataSource struct {
	client *portclient.Client
}

func organizationSecretDataSourceClient(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *portclient.Client {
	switch v := req.ProviderData.(type) {
	case nil:
		return nil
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

func (d *organizationSecretDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_secret"
}

func (d *organizationSecretDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = organizationSecretDataSourceSchema()
}

func (d *organizationSecretDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = organizationSecretDataSourceClient(req, resp)
}

func (d *organizationSecretDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with Port credentials before reading port_organization_secret.")
		return
	}
	var config organizationSecretReadModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := config.SecretName.ValueString()

	api, err := d.client.GetOrganizationSecret(ctx, name)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError("Organization secret not found",
			fmt.Sprintf("No port_organization_secret with secret_name %q exists in Port.", name))
		return
	}
	if err != nil {
		addOrganizationSecretError(&resp.Diagnostics, "read", name, err, "")
		return
	}
	state, diags := flattenOrganizationSecret(api, name)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
