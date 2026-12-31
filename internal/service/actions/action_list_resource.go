// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ list.ListResource              = (*actionListResource)(nil)
	_ list.ListResourceWithConfigure = (*actionListResource)(nil)
)

// NewActionListResource returns the port_action list resource (terraform query, Terraform 1.14 and later).
func NewActionListResource() list.ListResource {
	return &actionListResource{}
}

type actionListResource struct {
	client *portclient.Client
}

func (l *actionListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_action"
}

func (l *actionListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = actionListSchema()
}

func (l *actionListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	l.client = framework.ResourceClient(req, resp)
}

func actionListStrings(ctx context.Context, v types.List, diags *diag.Diagnostics) []string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	var out []string
	diags.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

func actionListFilter(ctx context.Context, config actionListConfigModel, diags *diag.Diagnostics) portclient.ActionListFilter {
	filter := portclient.ActionListFilter{
		ActionIdentifiers:             actionListStrings(ctx, config.ActionIdentifiers, diags),
		BlueprintIdentifiers:          actionListStrings(ctx, config.BlueprintIdentifiers, diags),
		Operations:                    actionListStrings(ctx, config.Operations, diags),
		TriggerEvents:                 actionListStrings(ctx, config.TriggerEvents, diags),
		TriggerEventActionIdentifiers: actionListStrings(ctx, config.TriggerEventActionIdentifiers, diags),
	}
	if !config.Published.IsNull() && !config.Published.IsUnknown() {
		published := config.Published.ValueBool()
		filter.Published = &published
	}
	if !config.TriggerType.IsNull() && !config.TriggerType.IsUnknown() {
		filter.TriggerType = config.TriggerType.ValueString()
	}
	if !config.Version.IsNull() && !config.Version.IsUnknown() {
		filter.Version = config.Version.ValueString()
	}
	return filter
}

// List returns every action that matches the filters, in one call (the route declares no pagination; a response with a
// continuation key is an error, never a truncated list). Each result carries the identity and a display name, and the
// resource only when it is asked for. The list answers every item from the one response, so there is no per-item read
// that could find an action gone: the skip-when-not-found rule has nothing to skip.
func (l *actionListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	var config actionListConfigModel
	diags := req.Config.Get(ctx, &config)
	if diags.HasError() {
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	if l.client == nil {
		diags.AddError("Port client not configured", "Configure the provider before listing actions.")
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	filter := actionListFilter(ctx, config, &diags)
	if diags.HasError() {
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	actions, err := l.client.ListActions(ctx, filter)
	if err != nil {
		diags.AddError("Listing port_action", err.Error())
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}

	stream.Results = func(push func(list.ListResult) bool) {
		var emitted int64
		for i := range actions {
			if req.Limit > 0 && emitted >= req.Limit {
				return
			}
			if !push(actionListResult(ctx, req, &actions[i])) {
				return
			}
			emitted++
		}
	}
}

func actionNullTimeouts() timeouts.Value {
	return timeouts.Value{Object: types.ObjectNull(map[string]attr.Type{
		"create": types.StringType, "read": types.StringType, "update": types.StringType, "delete": types.StringType,
	})}
}

// actionListResult builds one result. IncludeResource is checked first: without it the result carries identity and
// display name only. An item that cannot be read is an error result; the later items are still returned.
func actionListResult(ctx context.Context, req list.ListRequest, action *portclient.Action) list.ListResult {
	result := req.NewListResult(ctx)
	if action.Identifier == "" {
		result.Diagnostics.AddError("Listing port_action", "Port returned an action without an identifier.")
		return result
	}
	result.Diagnostics.Append(result.Identity.Set(ctx, actionIdentityModel{Identifier: types.StringValue(action.Identifier)})...)

	result.DisplayName = action.Identifier
	if action.Title != nil && *action.Title != "" {
		result.DisplayName = *action.Title
	}

	if req.IncludeResource {
		values, err := flattenAction(action, "", nil)
		if err != nil {
			result.Diagnostics.AddError(fmt.Sprintf("Reading port_action (%s)", action.Identifier), err.Error())
			return result
		}
		model := actionResourceModel{Timeouts: actionNullTimeouts()}
		model.apply(values)
		result.Diagnostics.Append(result.Resource.Set(ctx, &model)...)
	}
	return result
}
