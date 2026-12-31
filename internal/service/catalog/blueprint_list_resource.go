// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"iter"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ list.ListResource              = (*blueprintListResource)(nil)
	_ list.ListResourceWithConfigure = (*blueprintListResource)(nil)
)

// NewBlueprintListResource returns the port_blueprint list resource, registered from the init() in
// blueprint_resource.go.
func NewBlueprintListResource() list.ListResource {
	return &blueprintListResource{}
}

type blueprintListResource struct {
	client *portclient.Client
}

func (l *blueprintListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint"
}

func (l *blueprintListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = listschema.Schema{
		Description: "Lists the blueprints of a Port organization.",
		MarkdownDescription: "Lists the blueprints of a Port organization, system blueprints that start with `_` excluded. " +
			"It takes no filter. Port returns every blueprint in one unpaginated response, so an organization with many blueprints is read in full. " +
			"List resources need Terraform v1.14.0 or later.",
		Attributes: map[string]listschema.Attribute{},
	}
}

func (l *blueprintListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	l.client = framework.ResourceClient(req, resp)
}

func (l *blueprintListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	if l.client == nil {
		stream.Results = blueprintListError("Port client not configured", "Configure the provider before listing blueprints.")
		return
	}
	records, err := l.client.ListBlueprintRecords(ctx)
	if err != nil {
		stream.Results = blueprintListError("Listing port_blueprint", err.Error())
		return
	}

	stream.Results = func(push func(list.ListResult) bool) {
		var emitted int64
		for i := range records {
			if strings.HasPrefix(records[i].Identifier, "_") {
				continue
			}
			if req.Limit > 0 && emitted >= req.Limit {
				return
			}
			if !push(blueprintListResult(ctx, req, &records[i])) {
				return
			}
			emitted++
		}
	}
}

func blueprintListError(summary, detail string) iter.Seq[list.ListResult] {
	var diags diag.Diagnostics
	diags.AddError(summary, detail)
	return list.ListResultsStreamDiagnostics(diags)
}

// blueprintListResult builds one result: identity and display name always, the resource value only on request.
// The list response carries every field, so no per-blueprint read can come back not-found.
func blueprintListResult(ctx context.Context, req list.ListRequest, record *portclient.BlueprintRecord) list.ListResult {
	result := req.NewListResult(ctx)
	result.Diagnostics.Append(result.Identity.Set(ctx, blueprintIdentityModel{Identifier: types.StringValue(record.Identifier)})...)

	result.DisplayName = record.Identifier
	if record.Title != nil && *record.Title != "" {
		result.DisplayName = *record.Title
	}

	if req.IncludeResource {
		values, diags := flattenBlueprint(record, blueprintOwnership{}, blueprintNullReference())
		result.Diagnostics.Append(diags...)
		if result.Diagnostics.HasError() {
			return result
		}
		model := blueprintResourceModel{
			AllowPropertyTypeChange: types.BoolNull(),
			CreateCatalogPage:       types.BoolNull(),
			Force:                   types.BoolNull(),
		}
		blueprintApplyValues(&model, values)
		result.Diagnostics.Append(result.Resource.Set(ctx, &model)...)
	}
	return result
}
