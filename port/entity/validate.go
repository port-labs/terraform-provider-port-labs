package entity

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func (r *EntityResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var state EntityModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.NodeRunIdentifier.IsNull() || state.NodeRunIdentifier.ValueString() == "" {
		return
	}
	if state.RunID.IsNull() || state.RunID.ValueString() == "" {
		return
	}
	runID := state.RunID.ValueString()
	if !strings.HasPrefix(runID, "wfr_") {
		resp.Diagnostics.AddAttributeError(
			path.Root("run_id"),
			"Invalid workflow run association",
			"`node_run_identifier` requires `run_id` to be a workflow run identifier (`wfr_...`).",
		)
	}
}
