// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ datasource.DataSource              = (*searchDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*searchDataSource)(nil)
)

func init() {
	framework.RegisterDataSource("port_search", newSearchDataSource)
}

func newSearchDataSource() datasource.DataSource {
	return &searchDataSource{}
}

type searchDataSource struct {
	client *portclient.Client
}

const searchDataSourceDescription = "Provides details about the Port entities that match a search query. " +
	"Port returns every match in one response, so results are not paginated.\n\n" +
	"-> **Note:** Every matching entity is returned and stored in state. Scope `rules` (for example by `$blueprint`) " +
	"and use `include` to return only the fields you need.\n\n" +
	"-> **Note:** Port rejects a request body larger than 1 MiB with HTTP 413. The limit applies to the request, not to the result: " +
	"shorten or split `rules`.\n\n" +
	"-> **Note:** Zero matches is not an error: `entities` is an empty list. A blueprint that Port fails to search fails the read.\n\n" +
	"-> **Note:** Reading needs the `read:entities` scope and never writes to Port.\n\n" +
	"~> **Note:** Port's API reference marks `POST /v1/entities/search` as not supported and recommends searching one blueprint at a time. " +
	"This data source uses the route in the pinned API contract, so it can stop working if Port removes that route."

const searchCombinatorDescription = "Operator that combines the search rules. Allowed values are `and` and `or`."

const searchRulesDescription = "JSON array of search rules. Use `jsonencode()` to build it. " +
	"Each element is a rule (a property, an operator and a value, or one of the relation, empty, expired and property schema forms) " +
	"or a nested group with its own `combinator` and `rules`. " +
	"Terraform checks the operator, the required and allowed keys, and the kind of each value of every rule when it plans; " +
	"Port checks property names, value formats and blueprint existence when the data source is read."

const searchIncludeDescription = "Entity fields to return, for example `identifier` or `properties.name`. " +
	"Port returns all fields when omitted. Must have at least one element. Each element must be non-empty."

const searchExcludeDescription = "Entity fields to leave out of the result, for example `properties.name`. " +
	"Must have at least one element. Each element must be non-empty."

const searchExcludeCalculatedDescription = "Whether to leave calculated properties out of the returned entities. Port treats an omitted value as `false`."

const searchAttachTitleDescription = "Whether to attach the title of each related entity to the relations of the returned entities. " +
	"Port treats an omitted value as `false`."

const searchMatchingBlueprintsDescription = "Identifiers of the blueprints with matching entities, in ascending order."

const searchEntitiesDescription = "Entities that match the search, ordered by blueprint identifier and then by entity identifier."

const searchEntityIdentifierDescription = "Identifier of the entity. Null when `include` leaves it out."

const searchEntityBlueprintDescription = "Identifier of the blueprint of the entity, when Port returns it."

const searchEntityTitleDescription = "Title of the entity."

const searchEntityIconDescription = "Icon of the entity."

const searchEntityTeamsDescription = "Identifiers of the teams that own the entity. For a blueprint with union ownership, these are the teams of the source slice Port returns."

const searchEntityPropertiesDescription = "JSON object with the properties of the entity, as Port returns them. " +
	"Keys whose value is `null` are omitted. Use `jsondecode()` to read it."

const searchEntityRelationsDescription = "JSON object with the relations of the entity, as Port returns them. " +
	"Keys whose value is `null` are omitted. Use `jsondecode()` to read it."

func (d *searchDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_search"
}

func (d *searchDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		Description:         searchDataSourceDescription,
		MarkdownDescription: searchDataSourceDescription,
		Attributes: map[string]dschema.Attribute{
			"combinator": dschema.StringAttribute{
				Description:         searchCombinatorDescription,
				MarkdownDescription: searchCombinatorDescription,
				Required:            true,
				Validators: []validator.String{
					stringvalidator.OneOf("and", "or"),
				},
			},
			"rules": dschema.StringAttribute{
				Description:         searchRulesDescription,
				MarkdownDescription: searchRulesDescription,
				Required:            true,
				CustomType:          jsontypes.NormalizedType{},
				Validators: []validator.String{
					searchRulesValidator{},
				},
			},
			"include": dschema.ListAttribute{
				Description:         searchIncludeDescription,
				MarkdownDescription: searchIncludeDescription,
				Optional:            true,
				ElementType:         types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"exclude": dschema.ListAttribute{
				Description:         searchExcludeDescription,
				MarkdownDescription: searchExcludeDescription,
				Optional:            true,
				ElementType:         types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"exclude_calculated_properties": dschema.BoolAttribute{
				Description:         searchExcludeCalculatedDescription,
				MarkdownDescription: searchExcludeCalculatedDescription,
				Optional:            true,
			},
			"attach_title_to_relation": dschema.BoolAttribute{
				Description:         searchAttachTitleDescription,
				MarkdownDescription: searchAttachTitleDescription,
				Optional:            true,
			},
			"matching_blueprints": dschema.ListAttribute{
				Description:         searchMatchingBlueprintsDescription,
				MarkdownDescription: searchMatchingBlueprintsDescription,
				Computed:            true,
				ElementType:         types.StringType,
			},
			"entities": dschema.ListNestedAttribute{
				Description:         searchEntitiesDescription,
				MarkdownDescription: searchEntitiesDescription,
				Computed:            true,
				NestedObject: dschema.NestedAttributeObject{
					Attributes: map[string]dschema.Attribute{
						"identifier": dschema.StringAttribute{
							Description:         searchEntityIdentifierDescription,
							MarkdownDescription: searchEntityIdentifierDescription,
							Computed:            true,
						},
						"blueprint": dschema.StringAttribute{
							Description:         searchEntityBlueprintDescription,
							MarkdownDescription: searchEntityBlueprintDescription,
							Computed:            true,
						},
						"title": dschema.StringAttribute{
							Description:         searchEntityTitleDescription,
							MarkdownDescription: searchEntityTitleDescription,
							Computed:            true,
						},
						"icon": dschema.StringAttribute{
							Description:         searchEntityIconDescription,
							MarkdownDescription: searchEntityIconDescription,
							Computed:            true,
						},
						"teams": dschema.SetAttribute{
							Description:         searchEntityTeamsDescription,
							MarkdownDescription: searchEntityTeamsDescription,
							Computed:            true,
							ElementType:         types.StringType,
						},
						"properties": dschema.StringAttribute{
							Description:         searchEntityPropertiesDescription,
							MarkdownDescription: searchEntityPropertiesDescription,
							Computed:            true,
							CustomType:          jsontypes.NormalizedType{},
						},
						"relations": dschema.StringAttribute{
							Description:         searchEntityRelationsDescription,
							MarkdownDescription: searchEntityRelationsDescription,
							Computed:            true,
							CustomType:          jsontypes.NormalizedType{},
						},
					},
				},
			},
		},
	}
}

func (d *searchDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	switch v := req.ProviderData.(type) {
	case *providermeta.Meta:
		d.client = v.PortClient
	case *portclient.Client:
		d.client = v
	default:
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider.", req.ProviderData),
		)
	}
}

func (d *searchDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Port client not configured: configure the provider with credentials before reading port_search.")
		return
	}

	var config searchModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !searchRulesIsArray(config.Rules.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("rules"), "Invalid search rules", "rules must be a JSON array of search rules.")
		return
	}

	request, diags := searchRequestFromModel(ctx, config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	response, err := d.client.SearchEntities(ctx, request)
	if err != nil {
		searchAddError(&resp.Diagnostics, err)
		return
	}

	result, diags := flattenSearchResponse(ctx, response)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state := config
	state.Entities = result.Entities
	state.MatchingBlueprints = result.MatchingBlueprints
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// searchAddError maps a search failure to a diagnostic. A query Port rejects (404, 413, 422) is an error on rules,
// the only body field Terraform cannot validate fully; everything else is a plain error. Each carries Port's
// message, the HTTP status and the trace id, never a credential.
func searchAddError(diags searchDiagnostics, err error) {
	var apiErr *portclient.SearchAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError("Searching Port entities failed", err.Error())
		return
	}
	switch apiErr.StatusCode {
	case http.StatusRequestEntityTooLarge:
		diags.AddAttributeError(path.Root("rules"), "Search request too large",
			"The search request body exceeds Port's 1 MiB limit. Shorten or split rules. "+apiErr.Error())
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		diags.AddAttributeError(path.Root("rules"), "Port rejected the search", apiErr.Error())
	default:
		diags.AddError("Searching Port entities failed", apiErr.Error())
	}
}

// searchDiagnostics is the part of diag.Diagnostics that searchAddError needs.
type searchDiagnostics interface {
	AddError(summary, detail string)
	AddAttributeError(p path.Path, summary, detail string)
}
