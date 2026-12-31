// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.ResourceWithConfigure      = (*scorecardResource)(nil)
	_ resource.ResourceWithIdentity       = (*scorecardResource)(nil)
	_ resource.ResourceWithImportState    = (*scorecardResource)(nil)
	_ resource.ResourceWithValidateConfig = (*scorecardResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*scorecardResource)(nil)
)

type scorecardResource struct{ client *portclient.Client }

func NewScorecardResource() resource.Resource { return &scorecardResource{} }

func init() { framework.RegisterResource("port_scorecard", NewScorecardResource) }

func (r *scorecardResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scorecard"
}

func (r *scorecardResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = scorecardResourceSchema()
}

func (r *scorecardResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"blueprint":  identityschema.StringAttribute{RequiredForImport: true, Description: "Identifier of the blueprint that holds the scorecard."},
		"identifier": identityschema.StringAttribute{RequiredForImport: true, Description: "Identifier of the scorecard."},
	}}
}

func (r *scorecardResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// ValidateConfig checks what only several attributes together reveal: unique rule identifiers, unique level titles and
// a level for every rule. Unknown values are never rejected.
func (r *scorecardResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config scorecardModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(scorecardValidateRulesAndLevels(ctx, config)...)
}

// ModifyPlan keeps the plan empty when nothing the configuration controls changed. Terraform proposes a null
// value for an omitted `levels`, because the levels carry non-computed values in state, so the framework sees a change and
// marks every computed attribute unknown. When nothing else differs, the omitted `levels` keep the levels of state and
// so do the audit attributes, which only change when Port writes the scorecard. A plan that does change the scorecard
// stays as the framework made it, with those attributes unknown.
func (r *scorecardResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var config, plan, state scorecardModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !config.Levels.IsNull() {
		return
	}
	plan.Levels = state.Levels
	if scorecardPlanChangesScorecard(plan, state) {
		return
	}
	plan.UpdatedAt, plan.UpdatedBy = state.UpdatedAt, state.UpdatedBy
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

// scorecardPlanChangesScorecard reports whether the plan differs from state in anything but the audit attributes
// Port sets when it writes.
func scorecardPlanChangesScorecard(plan, state scorecardModel) bool {
	return !plan.Blueprint.Equal(state.Blueprint) || !plan.Identifier.Equal(state.Identifier) || !plan.Title.Equal(state.Title) ||
		!plan.Rules.Equal(state.Rules) || !plan.Filter.Equal(state.Filter) || !plan.Levels.Equal(state.Levels) ||
		!plan.Properties.Equal(state.Properties) || !plan.Relations.Equal(state.Relations) ||
		!plan.CreatedAt.Equal(state.CreatedAt) || !plan.CreatedBy.Equal(state.CreatedBy)
}

func scorecardValidateRulesAndLevels(ctx context.Context, config scorecardModel) diag.Diagnostics {
	var diags diag.Diagnostics
	levelTitles := map[string]bool{}
	levelsKnown := scorecardKnown(config.Levels)
	if levelsKnown {
		var levels []types.Object
		diags.Append(config.Levels.ElementsAs(ctx, &levels, false)...)
		for i, object := range levels {
			var level scorecardLevelModel
			if !scorecardKnown(object) || object.As(ctx, &level, basetypes.ObjectAsOptions{}).HasError() || !scorecardKnown(level.Title) {
				levelsKnown = false
				continue
			}
			title := level.Title.ValueString()
			if levelTitles[title] {
				diags.AddAttributeError(path.Root("levels").AtListIndex(i).AtName("title"), "Duplicate level title", fmt.Sprintf("The level title %q is used more than once. Level titles must be unique.", title))
			}
			levelTitles[title] = true
		}
	}
	if !scorecardKnown(config.Rules) {
		return diags
	}
	var rules []types.Object
	diags.Append(config.Rules.ElementsAs(ctx, &rules, false)...)
	seen := map[string]bool{}
	for i, object := range rules {
		var rule scorecardRuleModel
		if !scorecardKnown(object) || object.As(ctx, &rule, basetypes.ObjectAsOptions{}).HasError() {
			continue
		}
		if scorecardKnown(rule.Identifier) {
			id := rule.Identifier.ValueString()
			if seen[id] {
				diags.AddAttributeError(path.Root("rules").AtListIndex(i).AtName("identifier"), "Duplicate rule identifier", fmt.Sprintf("The rule identifier %q is used more than once. Rule identifiers must be unique within the scorecard.", id))
			}
			seen[id] = true
		}
		if levelsKnown && scorecardKnown(rule.Level) && !levelTitles[rule.Level.ValueString()] {
			diags.AddAttributeError(path.Root("rules").AtListIndex(i).AtName("level"), "Unknown rule level", fmt.Sprintf("The rule level %q is not one of the levels of the scorecard. It must match the title of a configured level.", rule.Level.ValueString()))
		}
	}
	return diags
}

func (r *scorecardResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing scorecards.")
		return
	}
	var plan scorecardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := scorecardExpand(ctx, plan, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	identity := scorecardIdentityModel{Blueprint: plan.Blueprint, Identifier: plan.Identifier}
	card, err := r.client.CreateScorecard(ctx, plan.Blueprint.ValueString(), body)
	var unreadable *portclient.ScorecardReadAfterWriteError
	var ambiguous *portclient.ScorecardAmbiguousCreateError
	switch {
	case err == nil:
	case errors.As(err, &unreadable):
		partial := scorecardIdentityOnlyModel(plan.Blueprint, plan.Identifier)
		resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &partial)...)
		resp.Diagnostics.AddError("Reading the created scorecard", fmt.Sprintf("Port created the scorecard but it could not be read back, so Terraform tracks it as tainted and replaces it on the next apply: %s", err))
		return
	case errors.Is(err, portclient.ErrConflict):
		resp.Diagnostics.AddAttributeError(path.Root("identifier"), "Scorecard already exists", fmt.Sprintf("A scorecard with this identifier already exists in blueprint %q. Import it with: terraform import port_scorecard.<name> %q. %s", plan.Blueprint.ValueString(), scorecardImportID(plan), err))
		return
	case errors.As(err, &ambiguous):
		resp.Diagnostics.AddError("Creating the scorecard failed", fmt.Sprintf("%s. Inspect it in Port; if it is the scorecard you want, import it with: terraform import port_scorecard.<name> %q.", err, scorecardImportID(plan)))
		return
	default:
		scorecardAddWriteError(&resp.Diagnostics, "Creating the scorecard", plan, err)
		return
	}
	state, diags := scorecardFlatten(ctx, card, plan.Blueprint, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *scorecardResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading scorecards.")
		return
	}
	var prior scorecardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identity := scorecardIdentityModel{Blueprint: prior.Blueprint, Identifier: prior.Identifier}
	card, err := r.client.GetScorecard(ctx, prior.Blueprint.ValueString(), prior.Identifier.ValueString())
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
		resp.Diagnostics.AddWarning("Scorecard not found", fmt.Sprintf("The scorecard %q of blueprint %q no longer exists in Port and is removed from the Terraform state.", prior.Identifier.ValueString(), prior.Blueprint.ValueString()))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading the scorecard", err.Error())
		return
	}
	state, diags := scorecardFlatten(ctx, card, prior.Blueprint, &prior)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *scorecardResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing scorecards.")
		return
	}
	var plan, prior scorecardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := scorecardExpand(ctx, plan, &prior)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	card, err := r.client.UpdateScorecard(ctx, plan.Blueprint.ValueString(), plan.Identifier.ValueString(), body)
	if err != nil {
		scorecardAddWriteError(&resp.Diagnostics, "Updating the scorecard", plan, err)
		return
	}
	state, diags := scorecardFlatten(ctx, card, plan.Blueprint, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &scorecardIdentityModel{Blueprint: plan.Blueprint, Identifier: plan.Identifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *scorecardResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before deleting scorecards.")
		return
	}
	var state scorecardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteScorecard(ctx, state.Blueprint.ValueString(), state.Identifier.ValueString()); err != nil {
		resp.Diagnostics.AddError("Deleting the scorecard", err.Error())
	}
}

func (r *scorecardResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var blueprint, identifier string
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity scorecardIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		blueprint, identifier = identity.Blueprint.ValueString(), identity.Identifier.ValueString()
		if !scorecardValidBlueprint(blueprint) || !scorecardValidIdentifier(identifier) {
			resp.Diagnostics.AddError("Invalid import identity", "The identity must have a valid blueprint and scorecard identifier.")
			return
		}
	} else {
		var err error
		if blueprint, identifier, err = scorecardParseImportID(req.ID); err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("blueprint"), blueprint)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &scorecardIdentityModel{Blueprint: types.StringValue(blueprint), Identifier: types.StringValue(identifier)})...)
}

// scorecardParseImportID splits "<blueprint>,<identifier>". Neither identifier grammar allows a comma, so exactly one
// comma separates them.
func scorecardParseImportID(id string) (string, string, error) {
	const format = "The import ID must be <blueprint>,<identifier>, for example \"service,quality\"."
	if strings.Count(id, ",") != 1 {
		return "", "", fmt.Errorf("%q is not valid. %s", id, format)
	}
	blueprint, identifier, _ := strings.Cut(id, ",")
	if !scorecardValidBlueprint(blueprint) || !scorecardValidIdentifier(identifier) {
		return "", "", fmt.Errorf("%q is not valid: the blueprint or the scorecard identifier is empty or uses characters Port does not allow. %s", id, format)
	}
	return blueprint, identifier, nil
}

func scorecardImportID(model scorecardModel) string {
	return model.Blueprint.ValueString() + "," + model.Identifier.ValueString()
}

// scorecardAddWriteError maps a failed create or update to a diagnostic on the attribute Port's answer points to.
func scorecardAddWriteError(diags *diag.Diagnostics, summary string, model scorecardModel, err error) {
	var apiErr *portclient.ScorecardAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, err.Error())
		return
	}
	switch apiErr.StatusCode {
	case 404:
		diags.AddAttributeError(path.Root("blueprint"), "Blueprint or scorecard not found", fmt.Sprintf("%s. Check that blueprint %q exists.", err, model.Blueprint.ValueString()))
	case 400, 422:
		target := "rules"
		if len(apiErr.DetailsPath) > 0 {
			if first, ok := apiErr.DetailsPath[0].(string); ok && scorecardOneOf(first, "rules", "filter", "levels", "properties", "relations", "title", "identifier") {
				target = first
			}
		}
		diags.AddAttributeError(path.Root(target), summary, err.Error())
	default:
		diags.AddError(summary, err.Error())
	}
}
