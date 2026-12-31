// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ list.ListResource              = (*entityListResource)(nil)
	_ list.ListResourceWithConfigure = (*entityListResource)(nil)
)

func init() {
	framework.RegisterListResource("port_entity", NewEntityListResource)
}

// NewEntityListResource returns the port_entity list resource.
func NewEntityListResource() list.ListResource { return &entityListResource{} }

type entityListResource struct {
	client *portclient.Client
}

func (l *entityListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entity"
}

func (l *entityListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	l.client = entityProviderClient(req.ProviderData, &resp.Diagnostics)
}

func (l *entityListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = entityListSchema()
}

// entityListError is a result that carries only an error and ends the list.
func entityListError(summary, detail string) list.ListResult {
	var diags diag.Diagnostics
	diags.AddError(summary, detail)
	return list.ListResult{Diagnostics: diags}
}

func (l *entityListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	include := req.IncludeResource // checked first: a list without resources needs no resource model
	stream.Results = func(push func(list.ListResult) bool) {
		if l.client == nil {
			push(entityListError("Port client not configured", "Configure the provider with client_id and client_secret or a token before listing entities."))
			return
		}
		var config struct {
			Blueprint types.String `tfsdk:"blueprint"`
		}
		var diags diag.Diagnostics
		diags.Append(req.Config.Get(ctx, &config)...)
		if diags.HasError() {
			push(list.ListResult{Diagnostics: diags})
			return
		}
		blueprint := config.Blueprint.ValueString()

		entities, err := l.client.ListEntities(ctx, blueprint)
		if errors.Is(err, portclient.ErrNotFound) {
			push(entityListError("Blueprint not found", fmt.Sprintf("Port has no blueprint %q. %s", blueprint, err)))
			return
		}
		if err != nil {
			push(entityListError(fmt.Sprintf("Listing port_entity in blueprint %q", blueprint), err.Error()))
			return
		}

		pushed := int64(0)
		for position, e := range entities {
			if req.Limit > 0 && pushed >= req.Limit {
				return
			}
			if e == nil || e.Identifier == "" {
				var warning diag.Diagnostics
				warning.AddWarning("Skipping an entity without identifier",
					fmt.Sprintf("Item %d of the list of blueprint %q has no identifier and is skipped.", position, blueprint))
				if !push(list.ListResult{Diagnostics: warning}) {
					return
				}
				continue
			}
			values := flattenEntity(e)
			result := req.NewListResult(ctx)
			result.DisplayName = values.Identifier
			if values.Title != nil && *values.Title != "" {
				result.DisplayName = *values.Title
			}
			result.Diagnostics.Append(entitySetIdentity(ctx, result.Identity, blueprint, values.Identifier)...)
			if include {
				model := entityModel{
					Blueprint:                    types.StringValue(blueprint),
					Identifier:                   types.StringValue(values.Identifier),
					CreateMissingRelatedEntities: types.BoolNull(),
					RunID:                        types.StringNull(),
				}
				imported, d := entityImportModel(ctx, values, model)
				result.Diagnostics.Append(d...)
				result.Diagnostics.Append(result.Resource.Set(ctx, &imported)...)
			}
			if !push(result) {
				return
			}
			pushed++
		}
	}
}
