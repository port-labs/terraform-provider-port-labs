// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ list.ListResource              = (*teamListResource)(nil)
	_ list.ListResourceWithConfigure = (*teamListResource)(nil)
)

// NewTeamListResource returns the port_team list resource. It is registered from the init() in team_resource.go.
func NewTeamListResource() list.ListResource {
	return &teamListResource{}
}

type teamListResource struct {
	client *portclient.Client
}

func (l *teamListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team"
}

func (l *teamListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = teamListConfigSchema()
}

func (l *teamListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	l.client = framework.ResourceClient(req, resp)
}

// List reads every team with one request and streams one result per team. It never calls Read or a per-team GET.
func (l *teamListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	if l.client == nil {
		stream.Results = teamListDiagnostics("Port client not configured", "Configure the provider before listing teams.")
		return
	}
	teams, err := l.client.ListTeams(ctx)
	if err != nil {
		stream.Results = teamListDiagnostics("Listing port_team", err.Error())
		return
	}

	stream.Results = func(push func(list.ListResult) bool) {
		var emitted int64
		for i := range teams {
			if req.Limit > 0 && emitted >= req.Limit {
				return
			}
			if !push(teamListResult(ctx, req, &teams[i])) {
				return
			}
			emitted++
		}
	}
}

// teamListResult builds one result. The resource value is set only when the caller asks for it, and it leaves users
// unset so a generated configuration never takes over membership that other tools manage.
func teamListResult(ctx context.Context, req list.ListRequest, team *portclient.Team) list.ListResult {
	result := req.NewListResult(ctx)
	if team.Name == "" {
		result.Diagnostics.AddError("Listing port_team", "Port returned a team without a name")
		return result
	}
	result.Diagnostics.Append(teamSetIdentity(ctx, result.Identity, team.Name)...)
	result.DisplayName = team.Name

	if req.IncludeResource {
		model, diags := flattenTeam(team, false)
		result.Diagnostics.Append(diags...)
		if result.Diagnostics.HasError() {
			return result
		}
		result.Diagnostics.Append(result.Resource.Set(ctx, &model)...)
	}
	return result
}

func teamListDiagnostics(summary, detail string) func(push func(list.ListResult) bool) {
	var diags diag.Diagnostics
	diags.AddError(summary, detail)
	return list.ListResultsStreamDiagnostics(diags)
}
