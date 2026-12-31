// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	lschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ list.ListResource              = (*scorecardListResource)(nil)
	_ list.ListResourceWithConfigure = (*scorecardListResource)(nil)
)

type scorecardListResource struct{ client *portclient.Client }

type scorecardListConfig struct {
	Blueprint types.String `tfsdk:"blueprint"`
}

func NewScorecardListResource() list.ListResource { return &scorecardListResource{} }

func init() { framework.RegisterListResource("port_scorecard", NewScorecardListResource) }

func (r *scorecardListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scorecard"
}

func (r *scorecardListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *scorecardListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = lschema.Schema{
		Description:         "Lists the Port scorecards of a blueprint.",
		MarkdownDescription: "Lists the Port scorecards of a blueprint.",
		Attributes: map[string]lschema.Attribute{
			"blueprint": lschema.StringAttribute{Required: true, Description: scorecardBlueprintDescription, MarkdownDescription: scorecardBlueprintDescription, Validators: []validator.String{scorecardBlueprintValidator{}}},
		},
	}
}

func (r *scorecardListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	var config scorecardListConfig
	diags := req.Config.Get(ctx, &config)
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider before listing scorecards.")
	}
	if diags.HasError() {
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	stream.Results = func(push func(list.ListResult) bool) {
		cards, err := r.client.ListScorecards(ctx, config.Blueprint.ValueString())
		if err != nil {
			var failure diag.Diagnostics
			failure.AddError("Listing scorecards", err.Error())
			push(list.ListResult{Diagnostics: failure})
			return
		}
		var emitted int64
		for _, card := range cards {
			if ctx.Err() != nil || (req.Limit > 0 && emitted >= req.Limit) {
				return
			}
			result := req.NewListResult(ctx)
			if !req.IncludeResource {
				result.Resource = nil
			}
			if card.Identifier == "" {
				result.Diagnostics.AddError("Listed scorecard has no identifier", fmt.Sprintf("Port returned a scorecard without an identifier for blueprint %q.", config.Blueprint.ValueString()))
				emitted++
				if !push(result) {
					return
				}
				continue
			}
			if req.IncludeResource {
				full, err := r.client.GetScorecard(ctx, config.Blueprint.ValueString(), card.Identifier)
				if errors.Is(err, portclient.ErrNotFound) {
					continue
				}
				if err != nil {
					result.Diagnostics.AddError("Reading the listed scorecard", err.Error())
					emitted++
					if !push(result) {
						return
					}
					continue
				}
				card = *full
				state, flattenDiags := scorecardFlatten(ctx, &card, config.Blueprint, nil)
				result.Diagnostics.Append(flattenDiags...)
				if !result.Diagnostics.HasError() {
					result.Diagnostics.Append(result.Resource.Set(ctx, &state)...)
				}
			}
			result.DisplayName = card.Title
			result.Diagnostics.Append(result.Identity.Set(ctx, &scorecardIdentityModel{Blueprint: config.Blueprint, Identifier: types.StringValue(card.Identifier)})...)
			emitted++
			if !push(result) {
				return
			}
		}
	}
}
