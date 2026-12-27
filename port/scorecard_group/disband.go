package scorecard_group

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.ResourceWithModifyPlan = &ScorecardGroupResource{}

type attributeGetter func(context.Context, path.Path, interface{}) diag.Diagnostics

func (r *ScorecardGroupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		r.validateSourceScorecard(ctx, req, resp)
		return
	}

	priorBlueprints, priorKnown := groupBlueprints(ctx, req.State.GetAttribute, &resp.Diagnostics)
	plannedBlueprints, plannedKnown := groupBlueprints(ctx, req.Plan.GetAttribute, &resp.Diagnostics)
	if priorKnown && plannedKnown && len(priorBlueprints) >= 2 && len(plannedBlueprints) == 1 {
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

// validateSourceScorecard fails the plan when the source scorecard is not found on any blueprint of the group.
// It skips the check when the blueprints are not known yet or when Port returns an error other than 404.
func (r *ScorecardGroupResource) validateSourceScorecard(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var source types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("convert_from_scorecard"), &source)...)
	if source.IsNull() || source.IsUnknown() || source.ValueString() == "" || r.portClient == nil {
		return
	}
	blueprints, known := groupBlueprints(ctx, req.Plan.GetAttribute, &resp.Diagnostics)
	if !known || len(blueprints) == 0 {
		return
	}
	for _, blueprint := range blueprints {
		_, statusCode, err := r.portClient.ReadScorecard(ctx, blueprint, source.ValueString())
		if err == nil || statusCode != 404 {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(
		path.Root("convert_from_scorecard"),
		"source scorecard not found",
		fmt.Sprintf("No scorecard %q exists on the blueprints of this group (%s). "+
			"The source scorecard must exist, and its blueprint must be in `blueprints` or be a key of `scorecards`.",
			source.ValueString(), strings.Join(blueprints, ", ")),
	)
}

// groupBlueprints returns the distinct blueprint identifiers in `blueprints` and `scorecards`.
// The second return value is false when a value is not known yet.
func groupBlueprints(ctx context.Context, get attributeGetter, diags *diag.Diagnostics) ([]string, bool) {
	var blueprints types.Set
	var scorecards types.Map
	diags.Append(get(ctx, path.Root("blueprints"), &blueprints)...)
	diags.Append(get(ctx, path.Root("scorecards"), &scorecards)...)
	if blueprints.IsUnknown() || scorecards.IsUnknown() {
		return nil, false
	}

	seen := make(map[string]struct{})
	var result []string
	add := func(blueprint string) {
		if _, ok := seen[blueprint]; ok {
			return
		}
		seen[blueprint] = struct{}{}
		result = append(result, blueprint)
	}
	for _, element := range blueprints.Elements() {
		blueprint, ok := element.(types.String)
		if !ok || blueprint.IsUnknown() {
			return nil, false
		}
		add(blueprint.ValueString())
	}
	for blueprint := range scorecards.Elements() {
		add(blueprint)
	}
	return result, true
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
	// Best-effort guess of the remaining scorecard identifier, based on Port's naming:
	// a converted group keeps the source identifier, and other members are `{blueprint}_{group}`.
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
