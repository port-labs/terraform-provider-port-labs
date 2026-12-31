// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/validate"
)

var (
	_ resource.Resource                   = (*actionResource)(nil)
	_ resource.ResourceWithConfigure      = (*actionResource)(nil)
	_ resource.ResourceWithImportState    = (*actionResource)(nil)
	_ resource.ResourceWithIdentity       = (*actionResource)(nil)
	_ resource.ResourceWithValidateConfig = (*actionResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*actionResource)(nil)
)

func init() {
	framework.RegisterResource("port_action", NewActionResource)
	framework.RegisterDataSource("port_action", NewActionDataSource)
	framework.RegisterListResource("port_action", NewActionListResource)
}

// actionDefaultTimeout is the default of every operation: two calls of at most four capped waits each fit inside it
// .
const actionDefaultTimeout = 5 * time.Minute

// The window in which a read straight after a write may still report 404 (read-after-write lag).
// Variables so unit tests run the path without real waiting.
var (
	actionReadAfterWriteWindow = 30 * time.Second
	actionReadAfterWriteStep   = 500 * time.Millisecond
)

// NewActionResource returns the port_action resource.
func NewActionResource() resource.Resource {
	return &actionResource{}
}

type actionResource struct {
	client *portclient.Client
}

func (r *actionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_action"
}

func (r *actionResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = actionResourceSchema(ctx)
}

func (r *actionResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = actionIdentitySchema()
}

func (r *actionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func actionSummary(verb, identifier string) string {
	return fmt.Sprintf("%s port_action (%s)", verb, identifier)
}

func actionImportHint(identifier string) string {
	return fmt.Sprintf("terraform import port_action.<name> %s", identifier)
}

func setActionIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, identifier types.String) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, actionIdentityModel{Identifier: identifier})
}

func actionTimeout(ctx context.Context, get func(context.Context, time.Duration) (time.Duration, diag.Diagnostics)) (context.Context, context.CancelFunc, diag.Diagnostics) {
	d, diags := get(ctx, actionDefaultTimeout)
	if diags.HasError() {
		return ctx, func() {}, diags
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	return ctx, cancel, diags
}

// actionErrorKeys maps the top-level request keys to the attribute that sets them, for attaching a Port error to the
// attribute its message names.
var actionErrorKeys = []struct{ api, tf string }{
	{"invocationMethod", "invocation_method"},
	{"requiredApproval", "required_approval"},
	{"approvalNotification", "approval_notification"},
	{"allowAnyoneToViewRuns", "allow_anyone_to_view_runs"},
	{"trigger", "trigger"},
	{"userInputs", "trigger"},
	{"title", "title"},
	{"icon", "icon"},
	{"description", "description"},
	{"publish", "publish"},
	{"identifier", "identifier"},
}

func actionErrorPath(status int, message string) (path.Path, bool) {
	lower := strings.ToLower(message)
	best, bestAt := "", -1
	for _, k := range actionErrorKeys {
		if at := strings.Index(lower, strings.ToLower(k.api)); at >= 0 && (bestAt < 0 || at < bestAt) {
			best, bestAt = k.tf, at
		}
	}
	if bestAt >= 0 {
		return path.Root(best), true
	}
	if status == http.StatusNotFound || status == http.StatusConflict {
		return path.Root("identifier"), true
	}
	return path.Empty(), false
}

// actionWriteDiagnostics maps a failed call to diagnostics: input errors (400, 404, 422) name the attribute Port's message
// names; authentication, rate-limit and server errors are general. The detail carries Port's message
// and trace ID and never the request.
func actionWriteDiagnostics(diags *diag.Diagnostics, summary string, err error, hint string) {
	var apiErr *portclient.ActionAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			detail := apiErr.Error()
			if hint != "" {
				detail += " " + hint
			}
			if p, ok := actionErrorPath(apiErr.Status, apiErr.Message); ok {
				diags.AddAttributeError(p, summary, detail)
				return
			}
			diags.AddError(summary, detail)
			return
		}
	}
	diags.AddError(summary, err.Error())
}

// actionReadAfterWrite reads the action, waiting out a short 404 window after a write.
func (r *actionResource) actionReadAfterWrite(ctx context.Context, identifier string) (*portclient.Action, error) {
	deadline := time.Now().Add(actionReadAfterWriteWindow)
	for {
		action, err := r.client.GetAction(ctx, identifier)
		if err == nil || !errors.Is(err, portclient.ErrNotFound) || time.Now().After(deadline) {
			return action, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(actionReadAfterWriteStep):
		}
	}
}

func (r *actionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing actions.")
		return
	}
	var plan actionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel, diags := actionTimeout(ctx, plan.Timeouts.Create)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	defer cancel()

	identifier := plan.Identifier.ValueString()
	summary := actionSummary("Creating", identifier)
	body, incomplete := expandAction(plan.valuesForWrite())
	if incomplete {
		resp.Diagnostics.AddError(summary, "The action definition still has values that are not known. Make every value of the definition known before applying.")
		return
	}

	action, err := r.client.CreateAction(ctx, body)
	if err != nil && !errors.Is(err, portclient.ErrActionResponseIncomplete) {
		r.createFailed(ctx, &resp.Diagnostics, identifier, summary, err)
		return
	}

	// The action exists now: keep its identity before anything else can fail, so a failure leaves a tainted resource
	// that can be replaced or imported, never an orphan.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(setActionIdentity(ctx, resp.Identity, plan.Identifier)...)
	if resp.Diagnostics.HasError() {
		return
	}

	readBack := false
	if err != nil {
		// 2xx without the {ok, action} envelope: read the action back.
		readBack = true
		if action, err = r.actionReadAfterWrite(ctx, identifier); err != nil {
			resp.Diagnostics.AddError(summary, fmt.Sprintf("Port accepted the action, but reading it back failed: %s. The action is kept in state and marked tainted.", err))
			return
		}
	}

	prior := plan.values()
	values, err := flattenAction(action, identifier, &prior)
	if err != nil {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("Port created the action, but its response could not be read: %s. The action is kept in state and marked tainted.", err))
		return
	}
	values = r.actionCompleteFromRead(ctx, &resp.Diagnostics, identifier, readBack, &prior, values)
	plan.apply(values)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// actionLeftUnknown reports whether the plan held a value for Port to fill in (unknown) that the write response left out.
// Terraform requires every unknown to be known after apply, and a state that holds null instead of what Port stores makes
// the next plan, which does not refresh, propose an update (the provider sets no default).
func actionLeftUnknown(planned, got actionValues) bool {
	for _, c := range []struct {
		planned, got attr.Value
	}{
		{planned.ApprovalNotification, got.ApprovalNotification},
		{planned.Publish, got.Publish},
		{planned.AllowAnyoneToViewRuns, got.AllowAnyoneToViewRuns},
		{planned.CreatedAt, got.CreatedAt},
		{planned.CreatedBy, got.CreatedBy},
		{planned.UpdatedAt, got.UpdatedAt},
		{planned.UpdatedBy, got.UpdatedBy},
		{actionNested(planned.Trigger, "automation", "condition", "combinator"), actionNested(got.Trigger, "automation", "condition", "combinator")},
	} {
		if c.planned != nil && c.planned.IsUnknown() && (c.got == nil || c.got.IsNull()) {
			return true
		}
	}
	return false
}

// actionCompleteFromRead returns the values to store after a write. When the write response left out a value the plan
// held unknown for Port to fill in, the action is read back and its values are stored instead: Port holds what it
// defaulted, and state must show it. alreadyRead is true when the values came from a GET, which is not repeated. When the
// read back fails the write response is kept with a warning, and the next refresh converges.
func (r *actionResource) actionCompleteFromRead(ctx context.Context, diags *diag.Diagnostics, identifier string, alreadyRead bool, prior *actionValues, values actionValues) actionValues {
	if alreadyRead || !actionLeftUnknown(*prior, values) {
		return values
	}
	read, err := r.actionReadAfterWrite(ctx, identifier)
	if err == nil {
		var fuller actionValues
		if fuller, err = flattenAction(read, identifier, prior); err == nil {
			return fuller
		}
	}
	diags.AddWarning(actionSummary("Reading", identifier), fmt.Sprintf("Port's answer to the write left out values it fills in, and reading the action back failed: %s. The next refresh stores them.", err))
	return values
}

// createFailed reports a failed create. The POST was sent once. After an ambiguous failure (a broken connection, a
// timeout or a 5xx) the action may or may not exist, and it may belong to someone else: the provider reads it once to
// tell the user, returns the original error in every case and never adopts what it finds.
func (r *actionResource) createFailed(ctx context.Context, diags *diag.Diagnostics, identifier, summary string, err error) {
	if errors.Is(err, portclient.ErrConflict) {
		diags.AddAttributeError(path.Root("identifier"), summary,
			fmt.Sprintf("%s. Port already has an action with this identifier; to manage it with Terraform, import it: %s", err, actionImportHint(identifier)))
		return
	}
	if !portclient.ActionAmbiguous(err) {
		actionWriteDiagnostics(diags, summary, err, "")
		return
	}
	lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, getErr := r.client.GetAction(lookup, identifier)
	var found string
	switch {
	case getErr == nil:
		found = fmt.Sprintf("An action with this identifier exists in Port now. It may have been created by this request or by someone else, so Terraform did not adopt it. Inspect it in Port; to manage it with Terraform, import it: %s", actionImportHint(identifier))
	case errors.Is(getErr, portclient.ErrNotFound):
		found = "No action with this identifier exists in Port, so the request most likely did not take effect. Apply again to retry."
	default:
		found = fmt.Sprintf("Terraform could not check whether the action exists (%s). Inspect Port before applying again.", getErr)
	}
	diags.AddError(summary, fmt.Sprintf("%s\n\n%s", err, found))
}

func (r *actionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing actions.")
		return
	}
	var state actionResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel, diags := actionTimeout(ctx, state.Timeouts.Read)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	defer cancel()

	identifier := state.Identifier.ValueString()
	action, err := r.client.GetAction(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Action not found", fmt.Sprintf("port_action %q no longer exists in Port and has been removed from state.", identifier))
		resp.Diagnostics.Append(setActionIdentity(ctx, resp.Identity, state.Identifier)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		actionWriteDiagnostics(&resp.Diagnostics, actionSummary("Reading", identifier), err, "")
		return
	}
	prior := state.values()
	values, err := flattenAction(action, identifier, &prior)
	if err != nil {
		resp.Diagnostics.AddError(actionSummary("Reading", identifier), err.Error())
		return
	}
	state.apply(values)
	resp.Diagnostics.Append(setActionIdentity(ctx, resp.Identity, state.Identifier)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *actionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing actions.")
		return
	}
	var plan, state actionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel, diags := actionTimeout(ctx, plan.Timeouts.Update)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	defer cancel()

	identifier := state.Identifier.ValueString()
	summary := actionSummary("Updating", identifier)
	body, incomplete := expandAction(plan.valuesForWrite())
	if incomplete {
		resp.Diagnostics.AddError(summary, "The action definition still has values that are not known. Make every value of the definition known before applying.")
		return
	}

	// The whole definition replaces the stored one (PUT): nothing is read and merged first, so a removed optional
	// argument is cleared. The identity stays set on every path.
	resp.Diagnostics.Append(setActionIdentity(ctx, resp.Identity, state.Identifier)...)
	action, err := r.client.UpdateAction(ctx, identifier, body)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(summary, "The action no longer exists in Port. Run terraform refresh or terraform plan to see it removed from state, then apply again to recreate it.")
		return
	}
	readBack := false
	if errors.Is(err, portclient.ErrActionResponseIncomplete) {
		readBack = true
		action, err = r.actionReadAfterWrite(ctx, identifier)
	}
	if err != nil {
		actionWriteDiagnostics(&resp.Diagnostics, summary, err, "")
		return
	}

	prior := plan.values()
	values, err := flattenAction(action, identifier, &prior)
	if err != nil {
		resp.Diagnostics.AddError(summary, fmt.Sprintf("Port updated the action, but its response could not be read: %s", err))
		return
	}
	values = r.actionCompleteFromRead(ctx, &resp.Diagnostics, identifier, readBack, &prior, values)
	plan.apply(values)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *actionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing actions.")
		return
	}
	var state actionResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel, diags := actionTimeout(ctx, state.Timeouts.Delete)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	defer cancel()

	identifier := state.Identifier.ValueString()
	if err := r.client.DeleteAction(ctx, identifier); err != nil {
		actionWriteDiagnostics(&resp.Diagnostics, actionSummary("Deleting", identifier), err, "")
	}
}

// ImportState accepts the action identifier as the import ID, or a resource identity (Terraform 1.12 and later).
func (r *actionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identifier string
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity actionIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	} else {
		identifier = req.ID
	}
	if !validate.ValidActionIdentifier(identifier) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected <action identifier>, got %q", identifier))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(setActionIdentity(ctx, resp.Identity, types.StringValue(identifier))...)
}

// ModifyPlan forces an update when approval_notification was removed from configuration while Port holds a notification
// other than its default: the attribute is Optional and Computed, so without this the plan keeps the stored
// value and the removal is never sent.
func (r *actionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	actionResetCombinator(ctx, req, resp)
	var config, state actionResourceModel
	if diags := req.Config.Get(ctx, &config); diags.HasError() {
		return
	}
	if diags := req.State.Get(ctx, &state); diags.HasError() {
		return
	}
	if !config.ApprovalNotification.IsNull() || state.ApprovalNotification.IsNull() || state.ApprovalNotification.IsUnknown() {
		return
	}
	if actionNotificationIsEmail(state.ApprovalNotification) {
		actionKeepStateWhenUnchanged(req, resp)
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("approval_notification"), types.ObjectUnknown(actionSpecApprovalNotification.elementObjectType().AttrTypes))...)
}

// actionCombinatorPath is the automation condition combinator, the one nested attribute Port fills in.
var actionCombinatorPath = path.Root("trigger").AtName("automation").AtName("condition").AtName("combinator")

// actionResetCombinator plans the automation condition combinator as unknown when it was removed from configuration
// while Port holds a value other than its default `and`: the attribute is Optional and Computed, so without this the
// plan keeps the stored value and the removal is never sent. The update then leaves it out and Port answers `and`.
func actionResetCombinator(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var config, state, plan types.String
	if req.Config.GetAttribute(ctx, actionCombinatorPath, &config).HasError() ||
		req.State.GetAttribute(ctx, actionCombinatorPath, &state).HasError() ||
		req.Plan.GetAttribute(ctx, actionCombinatorPath, &plan).HasError() {
		return
	}
	if !config.IsNull() || state.IsNull() || state.IsUnknown() || plan.IsNull() || plan.IsUnknown() || state.ValueString() == "and" {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, actionCombinatorPath, types.StringUnknown())...)
}

// actionServerFilled are the top-level attributes Port fills in when configuration leaves them out.
var actionServerFilled = map[string]bool{
	"approval_notification": true, "publish": true, "allow_anyone_to_view_runs": true,
	"created_at": true, "created_by": true, "updated_at": true, "updated_by": true,
}

// actionKeepStateWhenUnchanged makes the plan equal to the state when nothing the practitioner controls changed.
//
// Terraform core proposes null, not the prior value, for an Optional+Computed nested attribute whose configuration is
// null (approval_notification). The framework then sees a change between the proposed and the prior state and marks
// every computed attribute unknown, so an action whose approval_notification Port filled in with its default planned an
// update on every run (a non-empty plan straight after apply). When Port holds the default notification and no other
// configured attribute differs from the state, the plan is the state.
func actionKeepStateWhenUnchanged(req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var plan, state, config map[string]tftypes.Value
	if req.Plan.Raw.As(&plan) != nil || req.State.Raw.As(&state) != nil || req.Config.Raw.As(&config) != nil {
		return
	}
	for name, current := range state {
		switch {
		case !actionServerFilled[name]:
			planned := plan[name]
			if name == "trigger" {
				planned = actionAdoptDefaultCombinator(planned, current)
			}
			if !planned.Equal(current) {
				return
			}
		case name == "publish" || name == "allow_anyone_to_view_runs":
			if !config[name].IsNull() && !config[name].Equal(current) {
				return
			}
		}
	}
	resp.Plan.Raw = req.State.Raw
}

// actionAdoptDefaultCombinator replaces an unknown combinator in the planned trigger by the one the state holds when that
// is Port's default: the framework planned it unknown only because another computed attribute changed, and the value the
// state holds is what Port answers.
func actionAdoptDefaultCombinator(planned, state tftypes.Value) tftypes.Value {
	held, _, err := tftypes.WalkAttributePath(state, tftypes.NewAttributePath().WithAttributeName("automation").WithAttributeName("condition").WithAttributeName("combinator"))
	if err != nil {
		return planned
	}
	heldValue, ok := held.(tftypes.Value)
	if !ok || heldValue.IsNull() || !heldValue.IsKnown() {
		return planned
	}
	var def string
	if heldValue.As(&def) != nil || def != "and" {
		return planned
	}
	out, err := tftypes.Transform(planned, func(p *tftypes.AttributePath, v tftypes.Value) (tftypes.Value, error) {
		if p.Equal(tftypes.NewAttributePath().WithAttributeName("automation").WithAttributeName("condition").WithAttributeName("combinator")) && !v.IsKnown() {
			return heldValue, nil
		}
		return v, nil
	})
	if err != nil {
		return planned
	}
	return out
}

func actionNotificationIsEmail(o basetypes.ObjectValue) bool {
	email, ok := o.Attributes()["email"]
	return ok && !email.IsNull()
}

// ---- plan-time validation

var actionValidationAttribute = map[string]string{
	"trigger":              "trigger",
	"invocationMethod":     "invocation_method",
	"requiredApproval":     "required_approval",
	"approvalNotification": "approval_notification",
	"title":                "title",
	"icon":                 "icon",
	"description":          "description",
	"identifier":           "identifier",
	"publish":              "publish",
}

func actionNested(v attr.Value, names ...string) attr.Value {
	for _, name := range names {
		o, ok := v.(basetypes.ObjectValue)
		if !ok || o.IsNull() || o.IsUnknown() {
			return nil
		}
		v = o.Attributes()[name]
	}
	return v
}

func actionKnownString(v attr.Value) (string, bool) {
	s, ok := v.(basetypes.StringValue)
	if !ok || s.IsNull() || s.IsUnknown() {
		return "", false
	}
	return s.ValueString(), true
}

// actionEventChildren is the event child each event type needs, and the only one it allows.
var actionEventChildren = map[string][]string{
	"ENTITY_CREATED":         {"blueprint_identifier"},
	"ENTITY_UPDATED":         {"blueprint_identifier"},
	"ENTITY_DELETED":         {"blueprint_identifier"},
	"ANY_ENTITY_CHANGE":      {"blueprint_identifier"},
	"TIMER_PROPERTY_EXPIRED": {"blueprint_identifier", "property_identifier"},
	"RUN_CREATED":            {"action_identifier"},
	"RUN_UPDATED":            {"action_identifier"},
	"ANY_RUN_CHANGE":         {"action_identifier"},
}

// validateActionCrossFields checks the rules that span attributes and that only configuration shows.
func validateActionCrossFields(config *actionResourceModel, diags *diag.Diagnostics) {
	selfService := path.Root("trigger").AtName("self_service")
	if ss, ok := actionNested(config.Trigger, "self_service").(basetypes.ObjectValue); ok {
		condition := ss.Attributes()["condition"]
		if condition != nil && !condition.IsNull() {
			op, opKnown := actionKnownString(ss.Attributes()["operation"])
			if opKnown && op == "CREATE" {
				diags.AddAttributeError(selfService.AtName("condition"), "Invalid condition",
					"condition is allowed only when operation is DAY-2 or DELETE; a CREATE action has no entity to check.")
			}
			if bp := ss.Attributes()["blueprint_identifier"]; bp != nil && bp.IsNull() {
				diags.AddAttributeError(selfService.AtName("condition"), "Missing blueprint_identifier",
					"condition requires blueprint_identifier to be set, because the condition searches the entities of that blueprint.")
			}
		}
	}

	if ev, ok := actionNested(config.Trigger, "automation", "event").(basetypes.ObjectValue); ok {
		typeName, known := actionKnownString(ev.Attributes()["type"])
		if !known {
			return
		}
		needed, supported := actionEventChildren[typeName]
		if !supported {
			return
		}
		eventPath := path.Root("trigger").AtName("automation").AtName("event")
		for _, child := range []string{"blueprint_identifier", "property_identifier", "action_identifier"} {
			value := ev.Attributes()[child]
			required := false
			for _, n := range needed {
				required = required || n == child
			}
			switch {
			case required && value != nil && value.IsNull():
				diags.AddAttributeError(eventPath.AtName(child), "Missing event attribute", fmt.Sprintf("%s requires %s to be set.", typeName, child))
			case !required && value != nil && !value.IsNull():
				diags.AddAttributeError(eventPath.AtName(child), "Unexpected event attribute", fmt.Sprintf("%s does not use %s; remove it.", typeName, child))
			}
		}
	}
}

func validateActionTimeouts(t timeouts.Value, diags *diag.Diagnostics) {
	if t.IsNull() || t.IsUnknown() {
		return
	}
	for _, name := range []string{"create", "read", "update", "delete"} {
		raw, ok := actionKnownString(t.Attributes()[name])
		if !ok {
			continue
		}
		d, err := time.ParseDuration(raw)
		if err != nil {
			continue // the duration validator of the timeouts attribute reports it
		}
		if d <= 0 {
			diags.AddAttributeError(path.Root("timeouts").AtName(name), "Invalid timeout", fmt.Sprintf("%s must be a positive duration, got %q.", name, raw))
		}
	}
}

// ValidateConfig rejects at plan everything the configuration shows is wrong: the rules that span
// attributes, and then the whole definition against the pinned Port API schema. An unknown value is never an error and
// a definition with unknown values is not validated as a whole.
func (r *actionResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config actionResourceModel
	if diags := req.Config.Get(ctx, &config); diags.HasError() {
		return
	}
	validateActionTimeouts(config.Timeouts, &resp.Diagnostics)
	before := resp.Diagnostics.ErrorsCount()
	validateActionCrossFields(&config, &resp.Diagnostics)
	if resp.Diagnostics.ErrorsCount() > before {
		return
	}
	body, incomplete := expandAction(config.values())
	if incomplete {
		return
	}
	resp.Diagnostics.Append(validateActionBody(body)...)
}

// validateActionBody checks a complete request body against the pinned schema and attaches each violation to the
// top-level attribute its JSON pointer starts with, naming the pointer in the detail.
func validateActionBody(body map[string]any) diag.Diagnostics {
	var diags diag.Diagnostics
	doc := actionPinnedOnce()
	seen := map[string]bool{}
	violations := doc.Validate(doc.Schema, body, "")
	sort.SliceStable(violations, func(i, j int) bool { return violations[i].Pointer < violations[j].Pointer })
	for _, v := range violations {
		key := v.Pointer + "\x00" + v.Message
		if seen[key] {
			continue
		}
		seen[key] = true
		first := strings.SplitN(strings.TrimPrefix(v.Pointer, "/"), "/", 2)[0]
		if attrName, ok := actionValidationAttribute[first]; ok {
			diags.AddAttributeError(path.Root(attrName), "Invalid action definition", fmt.Sprintf("%s (checked against the pinned Port API schema)", v))
			continue
		}
		diags.AddError("Invalid action definition", fmt.Sprintf("%s (checked against the pinned Port API schema)", v))
	}
	return diags
}
