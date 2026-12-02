package scorecard_group

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.ResourceWithModifyPlan = &ScorecardGroupResource{}

func (r *ScorecardGroupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	priorMembers, priorKnown := memberCount(ctx, req.State.GetAttribute, &resp.Diagnostics)
	plannedMembers, plannedKnown := memberCount(ctx, req.Plan.GetAttribute, &resp.Diagnostics)
	if priorKnown && plannedKnown && priorMembers >= 2 && plannedMembers == 1 {
		resp.Diagnostics.AddWarning(
			"scorecard group will be disbanded",
			"This change shrinks the scorecard group from two or more blueprints to one blueprint. Port disbands the group: "+
				"the remaining scorecard becomes a standalone scorecard and keeps its rules and results. "+
				"After apply, the next refresh removes this port_scorecard_group from the Terraform state. "+
				"To manage the remaining scorecard, remove this resource from your configuration and import it with "+
				"`terraform import port_scorecard.<name> <blueprint>:<scorecard identifier>`.",
		)
	}

	var plannedSource, priorSource types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("convert_from_scorecard"), &plannedSource)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("convert_from_scorecard"), &priorSource)...)
	if !plannedSource.IsUnknown() && !plannedSource.Equal(priorSource) {
		resp.Diagnostics.AddAttributeWarning(
			path.Root("convert_from_scorecard"),
			"convert_from_scorecard has no effect after create",
			"convert_from_scorecard is only used when the scorecard group is created. Changing or removing it updates the Terraform state only.",
		)
	}
}

func memberCount(ctx context.Context, get func(context.Context, path.Path, interface{}) diag.Diagnostics, diags *diag.Diagnostics) (int, bool) {
	var blueprints types.Set
	var scorecards types.Map
	diags.Append(get(ctx, path.Root("blueprints"), &blueprints)...)
	diags.Append(get(ctx, path.Root("scorecards"), &scorecards)...)
	if blueprints.IsUnknown() || scorecards.IsUnknown() {
		return 0, false
	}
	return len(blueprints.Elements()) + len(scorecards.Elements()), true
}

func memberBlueprints(state *ScorecardGroupModel) []string {
	if len(state.Scorecards) > 0 {
		blueprints := make([]string, 0, len(state.Scorecards))
		for blueprint := range state.Scorecards {
			blueprints = append(blueprints, blueprint)
		}
		return blueprints
	}
	blueprints := make([]string, 0, len(state.Blueprints))
	for _, blueprint := range state.Blueprints {
		blueprints = append(blueprints, blueprint.ValueString())
	}
	return blueprints
}

func (r *ScorecardGroupResource) disbandedGroupMessage(ctx context.Context, groupIdentifier string, state *ScorecardGroupModel) string {
	message := fmt.Sprintf("Port disbanded the scorecard group %q because the update left it with one blueprint. "+
		"The remaining scorecard is now a standalone scorecard and keeps its rules and results. "+
		"The next refresh removes this port_scorecard_group from the Terraform state.", groupIdentifier)

	blueprints := memberBlueprints(state)
	if len(blueprints) != 1 {
		return message
	}
	blueprint := blueprints[0]
	candidates := []string{groupIdentifier, fmt.Sprintf("%s_%s", blueprint, groupIdentifier)}
	if source := state.ConvertFromScorecard.ValueString(); source != "" && source != groupIdentifier {
		candidates = append([]string{source}, candidates...)
	}
	for _, scorecardIdentifier := range candidates {
		if _, _, err := r.portClient.ReadScorecard(ctx, blueprint, scorecardIdentifier); err == nil {
			return message + fmt.Sprintf(" To manage it, remove this resource from your configuration and run "+
				"`terraform import port_scorecard.<name> %s:%s`.", blueprint, scorecardIdentifier)
		}
	}
	return message + fmt.Sprintf(" To manage it, remove this resource from your configuration and run "+
		"`terraform import port_scorecard.<name> %s:<scorecard identifier>`.", blueprint)
}
