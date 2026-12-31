// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                     = (*scorecardGroupResource)(nil)
	_ resource.ResourceWithConfigure        = (*scorecardGroupResource)(nil)
	_ resource.ResourceWithImportState      = (*scorecardGroupResource)(nil)
	_ resource.ResourceWithIdentity         = (*scorecardGroupResource)(nil)
	_ resource.ResourceWithConfigValidators = (*scorecardGroupResource)(nil)
	_ resource.ResourceWithValidateConfig   = (*scorecardGroupResource)(nil)
	_ resource.ResourceWithModifyPlan       = (*scorecardGroupResource)(nil)
)

// Timing of the read-back that follows a create whose response had no usable group. Tests shorten them.
var (
	scorecardGroupPropagationTimeout = 2 * time.Minute
	scorecardGroupReadBackoff        = 500 * time.Millisecond
)

const scorecardGroupMaxReadBackoff = 5 * time.Second

func NewScorecardGroupResource() resource.Resource {
	return &scorecardGroupResource{}
}

func init() {
	framework.RegisterResource("port_scorecard_group", NewScorecardGroupResource)
}

type scorecardGroupResource struct {
	client *portclient.Client
}

func (r *scorecardGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_scorecard_group"
}

func (r *scorecardGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = scorecardGroupResourceSchema()
}

func (r *scorecardGroupResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = scorecardGroupIdentitySchema()
}

func (r *scorecardGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *scorecardGroupResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("blueprints"), path.MatchRoot("scorecards")),
		resourcevalidator.RequiredTogether(path.MatchRoot("blueprints"), path.MatchRoot("rules")),
		resourcevalidator.Conflicting(path.MatchRoot("filters"), path.MatchRoot("scorecards")),
	}
}

func (r *scorecardGroupResource) notConfigured(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with credentials before managing scorecard groups: provider not configured.")
		return true
	}
	return false
}

func setScorecardGroupIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, identifier string) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, scorecardGroupIdentityModel{Identifier: types.StringValue(identifier)})
}

func (r *scorecardGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan, config scorecardGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	own, ownDiags := scorecardGroupOwnershipFromConfig(ctx, &config)
	resp.Diagnostics.Append(ownDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, bodyDiags := buildScorecardGroupBody(ctx, &plan, nil, own)
	resp.Diagnostics.Append(bodyDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := plan.Identifier.ValueString()

	// Terraform never enables scorecard groups: the list read must succeed before any POST is sent.
	if err := r.client.CheckScorecardGroupsEnabled(ctx); err != nil {
		addScorecardGroupNotEnabledError(&resp.Diagnostics, err)
		return
	}

	convertFrom := ""
	if !plan.ConvertFromScorecard.IsNull() && !plan.ConvertFromScorecard.IsUnknown() {
		convertFrom = plan.ConvertFromScorecard.ValueString()
	}
	var result *portclient.ScorecardGroupResponse
	var err error
	if convertFrom != "" {
		result, err = r.client.CreateScorecardGroupFromScorecard(ctx, convertFrom, body)
	} else {
		result, err = r.client.CreateScorecardGroup(ctx, body)
	}
	if err != nil && !errors.Is(err, portclient.ErrScorecardGroupUnusableBody) {
		if portclient.IsScorecardGroupAmbiguous(err) {
			r.addAmbiguousCreateError(ctx, &resp.Diagnostics, identifier, err)
			return
		}
		addScorecardGroupWriteError(&resp.Diagnostics, err, "Creating", convertFrom, identifier)
		return
	}

	var group *portclient.ScorecardGroup
	if err == nil && result != nil {
		group = result.Group
	}
	if group == nil {
		read, readErr := r.readCreatedScorecardGroup(ctx, identifier)
		if readErr != nil {
			resp.Diagnostics.AddError("Reading the created scorecard group failed",
				fmt.Sprintf("Port accepted the create request for %q but the group could not be read back: %s", identifier, readErr))
			return
		}
		group = read
	}

	state, projectDiags := projectScorecardGroup(ctx, flattenScorecardGroup(group), &plan, scorecardGroupProjectFollow, true)
	resp.Diagnostics.Append(projectDiags...)
	if projectDiags.HasError() {
		return
	}
	if state.Identifier.ValueString() == "" {
		state.Identifier = plan.Identifier
	}
	reconcileScorecardGroupMaps(ctx, &resp.Diagnostics, &plan, nil, own, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
}

// readCreatedScorecardGroup reads the group after a create whose response had no usable group. Port can answer
// 404 for a moment after a create, so a 404 is retried until the propagation timeout.
func (r *scorecardGroupResource) readCreatedScorecardGroup(ctx context.Context, identifier string) (*portclient.ScorecardGroup, error) {
	deadline := time.Now().Add(scorecardGroupPropagationTimeout)
	delay := scorecardGroupReadBackoff
	for {
		result, err := r.client.GetScorecardGroup(ctx, identifier)
		if err == nil && result.Group != nil {
			return result.Group, nil
		}
		if err == nil {
			err = portclient.ErrScorecardGroupUnusableBody
		}
		if !errors.Is(err, portclient.ErrNotFound) || time.Now().After(deadline) || ctx.Err() != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(delay):
		}
		delay *= 2
		if delay > scorecardGroupMaxReadBackoff {
			delay = scorecardGroupMaxReadBackoff
		}
	}
}

// addAmbiguousCreateError handles a POST that failed with a 5xx answer or no answer. One read tells whether the group
// exists. The provider never adopts it (a read proves existence, not ownership), never writes state and never
// sends the POST again.
func (r *scorecardGroupResource) addAmbiguousCreateError(ctx context.Context, diags *diag.Diagnostics, identifier string, createErr error) {
	_, readErr := r.client.GetScorecardGroup(ctx, identifier)
	switch {
	case errors.Is(readErr, portclient.ErrNotFound):
		diags.AddError("Creating the scorecard group failed",
			fmt.Sprintf("%s\n\nA read of %q found no group, so it was not created.", createErr, identifier))
	case readErr == nil:
		diags.AddError("Scorecard group may have been created",
			fmt.Sprintf("Port did not answer the create request cleanly (%s), and a scorecard group %q exists now. "+
				"Terraform cannot tell whether this request created it. Inspect the group in Port and, if it is yours, import it with:\n\n"+
				"terraform import port_scorecard_group.<name> %s", createErr, identifier, identifier))
	default:
		diags.AddError("Creating the scorecard group failed",
			fmt.Sprintf("%s\n\nChecking whether the group %q exists failed as well: %s. Inspect Port before you run apply again.", createErr, identifier, readErr))
	}
}

func (r *scorecardGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var state scorecardGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := state.Identifier.ValueString()

	importMode := false
	if req.Private != nil {
		data, keyDiags := req.Private.GetKey(ctx, scorecardGroupPrivateImportKey)
		resp.Diagnostics.Append(keyDiags...)
		importMode = len(data) > 0
	}

	result, err := r.client.GetScorecardGroup(ctx, identifier)
	if err == nil && result.Group == nil {
		err = portclient.ErrNotFound
		if !result.Disbanded {
			err = portclient.ErrScorecardGroupUnusableBody
		}
	}
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
		resp.Diagnostics.AddWarning("Scorecard group not found",
			fmt.Sprintf("The scorecard group %q no longer exists in Port and has been removed from the Terraform state.", identifier))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading scorecard group %q failed", identifier), err.Error())
		return
	}

	mode := scorecardGroupProjectFollow
	if importMode {
		mode = scorecardGroupProjectAll
	}
	projected, projectDiags := projectScorecardGroup(ctx, flattenScorecardGroup(result.Group), &state, mode, false)
	resp.Diagnostics.Append(projectDiags...)
	if projectDiags.HasError() {
		return
	}
	if importMode && resp.Private != nil {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, scorecardGroupPrivateImportKey, nil)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &projected)...)
	resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
}

func (r *scorecardGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan, state, config scorecardGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := state.Identifier.ValueString()
	own, ownDiags := scorecardGroupOwnershipFromConfig(ctx, &config)
	resp.Diagnostics.Append(ownDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	body, bodyDiags := buildScorecardGroupBody(ctx, &plan, &state, own)
	resp.Diagnostics.Append(bodyDiags...)
	priorBody, priorDiags := buildScorecardGroupBody(ctx, &state, &state, own)
	resp.Diagnostics.Append(priorDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only convert_from_scorecard (create-time only) differs: nothing to send.
	if scorecardGroupBodiesEqual(body, priorBody) {
		next := scorecardGroupPlanWithPriorComputed(ctx, plan, state)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
		return
	}

	result, err := r.client.PutScorecardGroup(ctx, identifier, body)
	if err != nil && !errors.Is(err, portclient.ErrScorecardGroupUnusableBody) {
		addScorecardGroupWriteError(&resp.Diagnostics, err, "Updating", "", identifier)
		return
	}

	var group *portclient.ScorecardGroup
	disbanded := false
	if err == nil && result != nil {
		group, disbanded = result.Group, result.Disbanded
	}
	if group == nil && !disbanded {
		read, readErr := r.client.GetScorecardGroup(ctx, identifier)
		switch {
		case errors.Is(readErr, portclient.ErrNotFound):
			disbanded = true
		case readErr != nil:
			resp.Diagnostics.AddError("Reading the updated scorecard group failed",
				fmt.Sprintf("Port accepted the update of %q but the group could not be read back: %s", identifier, readErr))
			return
		case read.Group == nil:
			disbanded = read.Disbanded
		default:
			group = read.Group
		}
	}
	if disbanded {
		resp.Diagnostics.AddWarning("Scorecard group disbanded", scorecardGroupDisbandedDetail(&plan, &state))
		next := scorecardGroupPlanWithPriorComputed(ctx, plan, state)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
		return
	}
	if group == nil {
		resp.Diagnostics.AddError("Reading the updated scorecard group failed",
			fmt.Sprintf("Port accepted the update of %q but returned no usable group.", identifier))
		return
	}

	next, projectDiags := projectScorecardGroup(ctx, flattenScorecardGroup(group), &plan, scorecardGroupProjectFollow, true)
	resp.Diagnostics.Append(projectDiags...)
	if projectDiags.HasError() {
		return
	}
	next.Identifier = state.Identifier
	reconcileScorecardGroupMaps(ctx, &resp.Diagnostics, &plan, &state, own, &next)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
}

// scorecardGroupPlanWithPriorComputed returns the plan with every unknown computed value taken from the prior state:
// the audit values, the levels and every unknown top-level JSON map, so no unknown is ever stored. A rule's maps are
// Optional only and never unknown.
func scorecardGroupPlanWithPriorComputed(ctx context.Context, plan, prior scorecardGroupModel) scorecardGroupModel {
	next := plan
	if next.Levels.IsUnknown() {
		next.Levels = prior.Levels
	}
	if next.CreatedAt.IsUnknown() {
		next.CreatedAt = prior.CreatedAt
	}
	if next.CreatedBy.IsUnknown() {
		next.CreatedBy = prior.CreatedBy
	}
	if next.UpdatedAt.IsUnknown() {
		next.UpdatedAt = prior.UpdatedAt
	}
	if next.UpdatedBy.IsUnknown() {
		next.UpdatedBy = prior.UpdatedBy
	}
	for _, pair := range []struct {
		target *jsontypes.Normalized
		from   jsontypes.Normalized
	}{
		{&next.GroupProperties, prior.GroupProperties},
		{&next.ScorecardProperties, prior.ScorecardProperties},
		{&next.GroupRelations, prior.GroupRelations},
		{&next.ScorecardRelations, prior.ScorecardRelations},
	} {
		if pair.target.IsUnknown() {
			*pair.target = pair.from
		}
	}
	return next
}

func scorecardGroupDisbandedDetail(plan, prior *scorecardGroupModel) string {
	remaining := scorecardGroupBlueprintNames(plan)
	group := prior.Identifier.ValueString()
	name := "the remaining scorecard"
	if len(remaining) == 1 {
		name = fmt.Sprintf("the scorecard %q for blueprint %q", remaining[0]+"_"+group, remaining[0])
		if !prior.ConvertFromScorecard.IsNull() && !prior.ConvertFromScorecard.IsUnknown() {
			name += fmt.Sprintf(" (or %q, when that blueprint is the one of the converted scorecard)", prior.ConvertFromScorecard.ValueString())
		}
	}
	return fmt.Sprintf("Port converted the scorecard group %q into a standalone scorecard: %s keeps its rules and results and is no longer part of a group. "+
		"Terraform removes the group from the state at the next refresh. To manage the remaining scorecard, import it with the port_scorecard resource.", group, name)
}

// scorecardGroupBlueprintNames lists the blueprints of a model in either shape. Unknown values give an empty list.
func scorecardGroupBlueprintNames(model *scorecardGroupModel) []string {
	var names []string
	switch {
	case !model.Scorecards.IsNull() && !model.Scorecards.IsUnknown():
		for key := range model.Scorecards.Elements() {
			names = append(names, key)
		}
	case !model.Blueprints.IsNull() && !model.Blueprints.IsUnknown():
		for _, element := range model.Blueprints.Elements() {
			if text, ok := element.(types.String); ok && !text.IsNull() && !text.IsUnknown() {
				names = append(names, text.ValueString())
			}
		}
	}
	sort.Strings(names)
	return names
}

func (r *scorecardGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var state scorecardGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := state.Identifier.ValueString()
	if err := r.client.DeleteScorecardGroup(ctx, identifier); err != nil && !errors.Is(err, portclient.ErrNotFound) {
		addScorecardGroupWriteError(&resp.Diagnostics, err, "Deleting", "", identifier)
	}
}

func (r *scorecardGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identifier := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity scorecardGroupIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	}
	if problem := scorecardGroupIdentifierProblem(identifier); problem != "" {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected a scorecard group identifier such as production-readiness, got %q: it %s.", identifier, problem))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(setScorecardGroupIdentity(ctx, resp.Identity, identifier)...)
	if resp.Private != nil {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, scorecardGroupPrivateImportKey, []byte(`{"v":1}`))...)
	}
}

// ---- plan-time checks ----

// scorecardGroupCollection is the part of types.List and types.Set that scorecardGroupObjects reads.
type scorecardGroupCollection interface {
	IsNull() bool
	IsUnknown() bool
	Elements() []attr.Value
}

func scorecardGroupObjects(list scorecardGroupCollection) ([]types.Object, bool) {
	if list.IsNull() || list.IsUnknown() {
		return nil, false
	}
	out := make([]types.Object, 0, len(list.Elements()))
	for _, element := range list.Elements() {
		object, ok := element.(types.Object)
		if !ok || object.IsNull() || object.IsUnknown() {
			return nil, false
		}
		out = append(out, object)
	}
	return out, true
}

func scorecardGroupStringAttribute(object types.Object, name string) (string, bool) {
	text, ok := object.Attributes()[name].(types.String)
	if !ok || text.IsNull() || text.IsUnknown() {
		return "", false
	}
	return text.ValueString(), true
}

func (r *scorecardGroupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config scorecardGroupModel
	if diags := req.Config.Get(ctx, &config); diags.HasError() {
		return // nested values are not known yet
	}

	levelTitles := map[string]bool{}
	levelsKnown := false
	if levels, ok := scorecardGroupObjects(config.Levels); ok {
		levelsKnown = true
		seen := map[string]bool{}
		for i, level := range levels {
			title, known := scorecardGroupStringAttribute(level, "title")
			if !known {
				levelsKnown = false
				continue
			}
			if seen[title] {
				resp.Diagnostics.AddAttributeError(path.Root("levels").AtListIndex(i).AtName("title"), "Duplicate level title",
					fmt.Sprintf("The level title %q is used more than once. Level titles must be unique.", title))
			}
			seen[title] = true
			levelTitles[title] = true
		}
	}

	checkRules := func(set types.Set, base path.Path) {
		rules, ok := scorecardGroupObjects(set)
		if !ok {
			return
		}
		// Rules are a set: an element has no readable path, so each diagnostic sits on the set attribute and names the
		// rule identifier in its detail.
		seen := map[string]bool{}
		for _, rule := range rules {
			identifier, hasIdentifier := scorecardGroupStringAttribute(rule, "identifier")
			if hasIdentifier {
				if seen[identifier] {
					resp.Diagnostics.AddAttributeError(base, "Duplicate rule identifier",
						fmt.Sprintf("The rule identifier %q is used more than once. Rule identifiers must be unique.", identifier))
				}
				seen[identifier] = true
			}
			if level, known := scorecardGroupStringAttribute(rule, "level"); known && levelsKnown && !levelTitles[level] {
				resp.Diagnostics.AddAttributeError(base, "Unknown level",
					fmt.Sprintf("The level %q of the rule %q is not one of the configured level titles.", level, identifier))
			}
		}
	}
	checkRules(config.Rules, path.Root("rules"))
	if !config.Scorecards.IsNull() && !config.Scorecards.IsUnknown() {
		for blueprint, element := range config.Scorecards.Elements() {
			member, ok := element.(types.Object)
			if !ok || member.IsNull() || member.IsUnknown() {
				continue
			}
			if rules, isSet := member.Attributes()["rules"].(types.Set); isSet {
				checkRules(rules, path.Root("scorecards").AtMapKey(blueprint).AtName("rules"))
			}
		}
	}

	if !config.Filters.IsNull() && !config.Filters.IsUnknown() && !config.Blueprints.IsNull() && !config.Blueprints.IsUnknown() {
		listed := map[string]bool{}
		complete := true
		for _, element := range config.Blueprints.Elements() {
			text, ok := element.(types.String)
			if !ok || text.IsNull() || text.IsUnknown() {
				complete = false
				continue
			}
			listed[text.ValueString()] = true
		}
		if complete {
			for key := range config.Filters.Elements() {
				if !listed[key] {
					resp.Diagnostics.AddAttributeError(path.Root("filters").AtMapKey(key), "Filter for a blueprint that is not in the group",
						fmt.Sprintf("The filter key %q is not listed in blueprints. Filter keys must be blueprints of the group.", key))
				}
			}
		}
	}
}

func (r *scorecardGroupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state, config scorecardGroupModel
	if diags := req.Plan.Get(ctx, &plan); diags.HasError() {
		return
	}
	if diags := req.Config.Get(ctx, &config); diags.HasError() {
		return
	}
	if diags := req.State.Get(ctx, &state); diags.HasError() {
		return
	}
	if !plan.ConvertFromScorecard.IsUnknown() && !plan.ConvertFromScorecard.Equal(state.ConvertFromScorecard) {
		resp.Diagnostics.AddAttributeWarning(path.Root("convert_from_scorecard"), "convert_from_scorecard applies on create only",
			"Port converts the scorecard only when the group is created. Changing or removing convert_from_scorecard changes nothing in Port; the new value is stored in the state only.")
	}
	before := scorecardGroupBlueprintNames(&state)
	after := scorecardGroupBlueprintNames(&plan)
	if len(before) >= 2 && len(after) == 1 {
		resp.Diagnostics.AddWarning("Shrinking the group to one blueprint can disband it",
			"When an update shrinks a group of two or more blueprints to a single blueprint, Port converts the group to a standalone scorecard: "+
				"the remaining scorecard is unlinked and kept, and the group entity is removed. Groups that already had one member are not converted.")
	}
	plan, restored := scorecardGroupRestoreUnsetMaps(ctx, plan, state, config)
	if unchanged, ok := scorecardGroupPlanWithoutChange(ctx, plan, state, config); ok {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &unchanged)...)
	} else if restored {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
}

// scorecardGroupRestoreUnsetMaps gives a JSON map the configuration does not set its prior value again where the
// framework planned it unknown. The framework marks every computed attribute with a null configuration unknown as
// soon as the plan differs from the state, which would show an unset map as "known after apply" on every update
// although Terraform never sends it. A map with no prior value stays unknown: Port may add keys.
func scorecardGroupRestoreUnsetMaps(ctx context.Context, plan, state, config scorecardGroupModel) (scorecardGroupModel, bool) {
	restored := false
	for _, pair := range []struct {
		target *jsontypes.Normalized
		config jsontypes.Normalized
		prior  jsontypes.Normalized
	}{
		{&plan.GroupProperties, config.GroupProperties, state.GroupProperties},
		{&plan.ScorecardProperties, config.ScorecardProperties, state.ScorecardProperties},
		{&plan.GroupRelations, config.GroupRelations, state.GroupRelations},
		{&plan.ScorecardRelations, config.ScorecardRelations, state.ScorecardRelations},
	} {
		if pair.config.IsNull() && pair.target.IsUnknown() && scorecardGroupKnownValue(pair.prior) {
			*pair.target = pair.prior
			restored = true
		}
	}
	return plan, restored
}

// scorecardGroupPlanWithoutChange keeps an unchanged group out of the diff. Terraform core proposes a null value for
// the omitted, computed levels, which makes the framework mark every computed attribute (including updated_at and
// updated_by) unknown and plan an update the configuration never asked for. When every configured value equals the
// state, the computed values are taken from the state again, so the plan is empty. A configured value that differs
// keeps the plan as it is. Levels are restored from the state only when the configuration omits them: configured levels
// whose value is unknown at plan time stay unknown.
func scorecardGroupPlanWithoutChange(ctx context.Context, plan, state, config scorecardGroupModel) (scorecardGroupModel, bool) {
	levelsOmitted := config.Levels.IsNull()
	// Only the maps the configuration sets are compared: an unset map is never sent and never a change,
	// whatever value the plan holds for it.
	planCompared, stateCompared := plan, state
	if own, diags := scorecardGroupOwnershipFromConfig(ctx, &config); !diags.HasError() {
		planCompared = scorecardGroupMaskUnowned(ctx, plan, own)
		stateCompared = scorecardGroupMaskUnowned(ctx, state, own)
	}
	unchanged := planCompared.Identifier.Equal(stateCompared.Identifier) &&
		planCompared.Title.Equal(stateCompared.Title) &&
		planCompared.Blueprints.Equal(stateCompared.Blueprints) &&
		planCompared.Rules.Equal(stateCompared.Rules) &&
		planCompared.Filters.Equal(stateCompared.Filters) &&
		planCompared.Scorecards.Equal(stateCompared.Scorecards) &&
		planCompared.GroupProperties.Equal(stateCompared.GroupProperties) &&
		planCompared.ScorecardProperties.Equal(stateCompared.ScorecardProperties) &&
		planCompared.GroupRelations.Equal(stateCompared.GroupRelations) &&
		planCompared.ScorecardRelations.Equal(stateCompared.ScorecardRelations) &&
		plan.ConvertFromScorecard.Equal(state.ConvertFromScorecard)
	if !unchanged {
		return plan, false
	}
	if !plan.Levels.IsUnknown() && !plan.Levels.Equal(state.Levels) {
		return plan, false
	}
	if plan.Levels.IsUnknown() && !levelsOmitted {
		return plan, false
	}
	return scorecardGroupPlanWithPriorComputed(ctx, plan, state), true
}

// ---- diagnostics ----

const scorecardGroupEnableStep = "Terraform never enables scorecard groups, because enabling is organization-wide and cannot be undone. " +
	"An organization admin enables them once with POST /v1/scorecards/enable-groups (the create:blueprints scope is needed). Then apply again."

func addScorecardGroupNotEnabledError(diags *diag.Diagnostics, err error) {
	diags.AddError("Scorecard groups are not enabled",
		fmt.Sprintf("Terraform checked that scorecard groups are enabled before creating the group, and Port answered: %s\n\nNo group was created. %s", err, scorecardGroupEnableStep))
}

// scorecardGroupAttributeFor maps the first segment of a Port error path to the attribute that sets it.
func scorecardGroupAttributeFor(detailsPath string) string {
	segment := strings.TrimLeft(detailsPath, "$/.")
	if end := strings.IndexAny(segment, ".[/"); end >= 0 {
		segment = segment[:end]
	}
	switch segment {
	case "groupProperties":
		return "group_properties"
	case "scorecardProperties":
		return "scorecard_properties"
	case "groupRelations":
		return "group_relations"
	case "scorecardRelations":
		return "scorecard_relations"
	case "rules", "filters", "scorecards", "levels", "blueprints", "title", "identifier":
		return segment
	}
	return ""
}

func addScorecardGroupWriteError(diags *diag.Diagnostics, err error, action, convertFrom, identifier string) {
	var apiErr *portclient.ScorecardGroupAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(fmt.Sprintf("%s scorecard group %q failed", action, identifier), err.Error())
		return
	}
	detail := apiErr.Error()
	switch {
	case apiErr.StatusCode == 403 && apiErr.Code == "scorecard_groups_disabled":
		diags.AddError("Scorecard groups are not enabled", fmt.Sprintf("Port answered: %s\n\n%s", detail, scorecardGroupEnableStep))
	case apiErr.StatusCode == 409 || strings.Contains(strings.ToLower(apiErr.Message), "already exists"):
		diags.AddAttributeError(path.Root("identifier"), "Scorecard group already exists",
			fmt.Sprintf("%s\n\nTo manage an existing group, import it with:\n\nterraform import port_scorecard_group.<name> %s\n\n"+
				"A member scorecard named {blueprint}_%s that already exists as a standalone scorecard blocks the create. "+
				"Use convert_from_scorecard to turn a standalone scorecard into a member.", detail, identifier, identifier))
	case apiErr.StatusCode == 404 && convertFrom != "":
		diags.AddAttributeError(path.Root("convert_from_scorecard"), "Port rejected the scorecard group",
			fmt.Sprintf("The source scorecard %q was not found, or its blueprint is not one of the group's blueprints. %s", convertFrom, detail))
	case apiErr.StatusCode == 400 || apiErr.StatusCode == 404 || apiErr.StatusCode == 413 || apiErr.StatusCode == 422:
		if attribute := scorecardGroupAttributeFor(apiErr.DetailsPath); attribute != "" {
			diags.AddAttributeError(path.Root(attribute), "Port rejected the scorecard group",
				fmt.Sprintf("Port rejected the value at %s: %s", apiErr.DetailsPath, detail))
			return
		}
		diags.AddError("Port rejected the scorecard group", detail)
	default:
		diags.AddError(fmt.Sprintf("%s scorecard group %q failed", action, identifier), detail)
	}
}
