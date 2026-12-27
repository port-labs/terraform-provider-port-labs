package system_blueprint

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

var _ resource.ResourceWithValidateConfig = &Resource{}

func (r *Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var state SystemBlueprintModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.Identifier.IsNull() || state.Identifier.IsUnknown() {
		return
	}

	validateAgentSystemBlueprintExtensions(resp, state.Identifier.ValueString(), &state)
}