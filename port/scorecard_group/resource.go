package scorecard_group

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/cli"
)

var _ resource.Resource = &ScorecardGroupResource{}
var _ resource.ResourceWithImportState = &ScorecardGroupResource{}
var _ resource.ResourceWithValidateConfig = &ScorecardGroupResource{}

func NewScorecardGroupResource() resource.Resource {
	return &ScorecardGroupResource{}
}

type ScorecardGroupResource struct {
	portClient *cli.PortClient
}

func (r *ScorecardGroupResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scorecard_group"
}

func (r *ScorecardGroupResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.portClient = req.ProviderData.(*cli.PortClient)
}

func validateScorecardGroupConfiguration(state *ScorecardGroupModel) error {
	hasScorecards := len(state.Scorecards) > 0
	hasSharedRules := len(state.Blueprints) > 0 || len(state.Rules) > 0 || len(state.Filters) > 0

	switch {
	case hasScorecards && hasSharedRules:
		return fmt.Errorf("cannot configure both `scorecards` and shared-rules fields (`blueprints`, `rules`, or `filters`)")
	case !hasScorecards && !hasSharedRules:
		return fmt.Errorf("must configure either `scorecards` or shared-rules fields (`blueprints` and `rules`)")
	case hasSharedRules && (len(state.Blueprints) == 0 || len(state.Rules) == 0):
		return fmt.Errorf("shared-rules mode requires both `blueprints` and `rules`")
	}

	if len(state.Filters) > 0 {
		blueprints := make(map[string]struct{}, len(state.Blueprints))
		for _, blueprint := range state.Blueprints {
			blueprints[blueprint.ValueString()] = struct{}{}
		}
		for blueprintID := range state.Filters {
			if _, ok := blueprints[blueprintID]; !ok {
				return fmt.Errorf("filters key %q must be one of the configured blueprints", blueprintID)
			}
		}
	}

	return nil
}

func (r *ScorecardGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var state *ScorecardGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := validateScorecardGroupConfiguration(state); err != nil {
		resp.Diagnostics.AddError("invalid scorecard group configuration", err.Error())
		return
	}

	group, err := scorecardGroupResourceToPortBody(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("failed to convert scorecard group resource to body", err.Error())
		return
	}

	var createdGroup *cli.ScorecardGroup
	if sourceScorecard := state.ConvertFromScorecard.ValueString(); sourceScorecard != "" {
		createdGroup, err = r.portClient.CreateScorecardGroupFromScorecard(ctx, sourceScorecard, group)
	} else {
		createdGroup, err = r.portClient.CreateScorecardGroup(ctx, group)
	}
	if err != nil {
		resp.Diagnostics.AddError("failed to create scorecard group", err.Error())
		return
	}

	if err := r.refreshScorecardGroupState(ctx, state, createdGroup, false); err != nil {
		resp.Diagnostics.AddError("scorecard group state was not applied by the API", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ScorecardGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state *ScorecardGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	group, statusCode, err := r.portClient.ReadScorecardGroup(ctx, state.Identifier.ValueString())
	if err != nil {
		if statusCode == 404 {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("failed to read scorecard group", err.Error())
		return
	}

	if err := r.refreshScorecardGroupState(ctx, state, group, true); err != nil {
		resp.Diagnostics.AddError("failed to refresh scorecard group state", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ScorecardGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state *ScorecardGroupModel
	var previousState *ScorecardGroupModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &previousState)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := validateScorecardGroupConfiguration(state); err != nil {
		resp.Diagnostics.AddError("invalid scorecard group configuration", err.Error())
		return
	}

	group, err := scorecardGroupResourceToPortBody(ctx, state)
	if err != nil {
		resp.Diagnostics.AddError("failed to convert scorecard group resource to body", err.Error())
		return
	}

	updatedGroup, err := r.portClient.UpdateScorecardGroup(ctx, previousState.Identifier.ValueString(), group)
	if err != nil {
		resp.Diagnostics.AddError("failed to update scorecard group", err.Error())
		return
	}
	if updatedGroup == nil {
		groupIdentifier := previousState.Identifier.ValueString()
		readGroup, statusCode, err := r.portClient.ReadScorecardGroup(ctx, groupIdentifier)
		if err != nil {
			if statusCode != 404 {
				resp.Diagnostics.AddError("failed to read scorecard group after update", err.Error())
				return
			}
			resp.Diagnostics.AddWarning("scorecard group was disbanded", r.disbandedGroupMessage(ctx, groupIdentifier, state))
			state.ID = previousState.ID
			state.CreatedAt = previousState.CreatedAt
			state.CreatedBy = previousState.CreatedBy
			state.UpdatedAt = previousState.UpdatedAt
			state.UpdatedBy = previousState.UpdatedBy
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
		updatedGroup = readGroup
	}

	if err := r.refreshScorecardGroupState(ctx, state, updatedGroup, false); err != nil {
		resp.Diagnostics.AddError("scorecard group state was not applied by the API", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ScorecardGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state *ScorecardGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.portClient.DeleteScorecardGroup(ctx, state.Identifier.ValueString()); err != nil {
		resp.Diagnostics.AddError("failed to delete scorecard group", err.Error())
		return
	}
}

func (r *ScorecardGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), req.ID)...)
}
