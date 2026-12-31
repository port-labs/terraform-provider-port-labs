// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*serviceAccountDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*serviceAccountDataSource)(nil)
)

// NewServiceAccountDataSource returns the port_service_account data source.
func NewServiceAccountDataSource() datasource.DataSource {
	return &serviceAccountDataSource{}
}

type serviceAccountDataSource struct {
	client *portclient.Client
}

func (d *serviceAccountDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_account"
}

func (d *serviceAccountDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = serviceAccountDataSourceSchema()
}

func (d *serviceAccountDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	switch v := req.ProviderData.(type) {
	case nil:
		return
	case *providermeta.Meta:
		d.client = v.PortClient
	case *portclient.Client:
		d.client = v
	default:
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData))
	}
}

func (d *serviceAccountDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config serviceAccountDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with Port credentials before reading service accounts.")
		return
	}

	identifier := config.Identifier.ValueString()
	summary := fmt.Sprintf("Reading port_service_account data source (%s)", identifier)
	entity, err := d.client.GetServiceAccount(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("Service account %q not found in Port.", identifier))
		return
	}
	if err != nil {
		serviceAccountAddError(&resp.Diagnostics, summary, err, false)
		return
	}
	if err := checkServiceAccountType(entity); err != nil {
		resp.Diagnostics.AddError(summary, err.Error())
		return
	}

	var flat serviceAccountModel
	flattenServiceAccount(entity, &flat)
	state := serviceAccountDataSourceFromModel(&flat)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
