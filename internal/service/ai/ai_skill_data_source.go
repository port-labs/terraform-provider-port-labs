// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*aiSkillDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*aiSkillDataSource)(nil)
)

// NewAiSkillDataSource returns the port_ai_skill data source.
func NewAiSkillDataSource() datasource.DataSource {
	return &aiSkillDataSource{}
}

type aiSkillDataSource struct {
	client *portclient.Client
}

func (d *aiSkillDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ai_skill"
}

func (d *aiSkillDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = aiSkillDataSourceSchema()
}

func (d *aiSkillDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *aiSkillDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config aiSkillDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider with Port credentials before reading AI skills.")
		return
	}

	identifier := config.Identifier.ValueString()
	entity, err := d.client.GetAISkill(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_ai_skill data source (%s)", identifier),
			fmt.Sprintf("The AI skill %q was not found in Port.", identifier))
		return
	}
	if err != nil {
		aiSkillAddError(&resp.Diagnostics, fmt.Sprintf("Reading port_ai_skill data source (%s)", identifier), err, false)
		return
	}

	var flat aiSkillModel
	resp.Diagnostics.Append(flattenAiSkill(ctx, entity, &flat)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := aiSkillDataSourceFromModel(&flat)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
