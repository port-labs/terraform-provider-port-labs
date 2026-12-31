// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*blueprintResource)(nil)
	_ resource.ResourceWithConfigure   = (*blueprintResource)(nil)
	_ resource.ResourceWithImportState = (*blueprintResource)(nil)
	_ resource.ResourceWithIdentity    = (*blueprintResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*blueprintResource)(nil)
)

func init() {
	framework.RegisterResource("port_blueprint", NewBlueprintResource)
	framework.RegisterDataSource("port_blueprint", NewBlueprintDataSource)
	framework.RegisterListResource("port_blueprint", NewBlueprintListResource)
}

// NewBlueprintResource returns the port_blueprint resource.
func NewBlueprintResource() resource.Resource {
	return &blueprintResource{}
}

type blueprintResource struct {
	client *portclient.Client
}

func (r *blueprintResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint"
}

func (r *blueprintResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = blueprintResourceSchema()
}

func (r *blueprintResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = blueprintIdentitySchema()
}

func (r *blueprintResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// ModifyPlan rejects, at plan, a change of a property type that was not allowed: Port deletes the property's
// values on every entity when the type changes. A changed identifier replaces the blueprint, which is
// created whole, so the checks that guard an in-place PATCH do not apply.
func (r *blueprintResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state blueprintResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || plan.Schema.IsUnknown() || state.Schema.IsNull() {
		return
	}
	if !plan.Identifier.Equal(state.Identifier) {
		return
	}
	steps, _ := expandBlueprintPatch(plan, state, blueprintOwnership{}, blueprintPatchContext{})
	for _, change := range steps.Unsupported {
		resp.Diagnostics.AddError("Change Port cannot make", blueprintUnsupportedDetail(change))
	}
	if plan.AllowPropertyTypeChange.ValueBool() || plan.AllowPropertyTypeChange.IsUnknown() {
		return
	}
	for _, key := range blueprintPropertyTypeChanges(plan.Schema, state.Schema) {
		resp.Diagnostics.AddAttributeError(path.Root("schema"), "Property type change",
			fmt.Sprintf("The type of property %q changes. Port deletes the values of the property on every entity when its type changes. "+
				"Set allow_property_type_change = true to accept that.", key))
	}
}

func (r *blueprintResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprints.")
		return
	}
	var plan blueprintResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := plan.Identifier.ValueString()
	opts := portclient.BlueprintCreateOptions{}
	if !plan.CreateCatalogPage.IsNull() && !plan.CreateCatalogPage.IsUnknown() {
		value := plan.CreateCatalogPage.ValueBool()
		opts.CreateCatalogPage = &value
	}
	record, err := r.client.CreateBlueprintRecord(ctx, expandBlueprintCreate(plan), opts)
	if err != nil {
		blueprintWriteDiagnostics(&resp.Diagnostics, blueprintSummary("Creating", identifier), err, blueprintCreateHint(identifier))
		return
	}
	resp.Diagnostics.Append(setBlueprintIdentity(ctx, resp.Identity, types.StringValue(record.Identifier))...)

	owned, ownedDiags := blueprintOwnedFromPlan(plan)
	resp.Diagnostics.Append(ownedDiags...)
	values, valueDiags := flattenBlueprint(record, owned, blueprintReferenceOf(plan))
	resp.Diagnostics.Append(valueDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state := plan
	blueprintApplyValues(&state, values)
	if resp.Private != nil {
		resp.Diagnostics.Append(writeBlueprintOwnership(ctx, resp.Private, owned)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *blueprintResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprints.")
		return
	}
	var state blueprintResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := state.Identifier.ValueString()
	record, err := r.client.GetBlueprintRecord(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Blueprint not found",
			fmt.Sprintf("port_blueprint %q no longer exists and has been removed from state.", identifier))
		resp.Diagnostics.Append(setBlueprintIdentity(ctx, resp.Identity, state.Identifier)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		blueprintWriteDiagnostics(&resp.Diagnostics, blueprintSummary("Reading", identifier), err, "")
		return
	}

	owned, ownedDiags := readBlueprintOwnership(ctx, req.Private)
	resp.Diagnostics.Append(ownedDiags...)
	values, valueDiags := flattenBlueprint(record, owned, blueprintReferenceOf(state))
	resp.Diagnostics.Append(valueDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	blueprintApplyValues(&state, values)
	resp.Diagnostics.Append(setBlueprintIdentity(ctx, resp.Identity, state.Identifier)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *blueprintResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprints.")
		return
	}
	var plan, state blueprintResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := state.Identifier.ValueString()
	summary := blueprintSummary("Updating", identifier)
	priorOwned, priorDiags := readBlueprintOwnership(ctx, req.Private)
	resp.Diagnostics.Append(priorDiags...)
	steps, stepDiags := expandBlueprintPatch(plan, state, priorOwned, blueprintPatchContext{})
	resp.Diagnostics.Append(stepDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, change := range steps.Unsupported {
		resp.Diagnostics.AddError(summary, blueprintUnsupportedDetail(change))
	}
	if resp.Diagnostics.HasError() {
		return
	}

	if len(steps.Bodies) > 0 && (steps.NeedsCurrent || len(steps.NewKeys) > 0) {
		current, err := r.client.GetBlueprintRecord(ctx, identifier)
		if err != nil {
			blueprintWriteDiagnostics(&resp.Diagnostics, summary, err, "")
			return
		}
		if blueprintReportConflicts(&resp.Diagnostics, summary, identifier, steps.NewKeys, current, plan.Force.ValueBool()) {
			return
		}
		steps, stepDiags = expandBlueprintPatch(plan, state, priorOwned, blueprintPatchContext{Current: current})
		resp.Diagnostics.Append(stepDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	owned, ownedDiags := blueprintOwnedFromPlan(plan)
	resp.Diagnostics.Append(ownedDiags...)

	var record *portclient.BlueprintRecord
	for _, body := range steps.Bodies {
		patched, err := r.client.PatchBlueprintRecord(ctx, identifier, body)
		if err != nil {
			blueprintWriteDiagnostics(&resp.Diagnostics, summary, err, "")
			return
		}
		record = patched
	}

	next := plan
	next.Identifier = state.Identifier
	if record != nil {
		values, valueDiags := flattenBlueprint(record, owned, blueprintReferenceOf(plan))
		resp.Diagnostics.Append(valueDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
		blueprintApplyValues(&next, values)
	} else {
		next.UpdatedAt = state.UpdatedAt
		next.UpdatedBy = state.UpdatedBy
	}

	if resp.Private != nil {
		resp.Diagnostics.Append(writeBlueprintOwnership(ctx, resp.Private, owned)...)
	}
	resp.Diagnostics.Append(setBlueprintIdentity(ctx, resp.Identity, next.Identifier)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *blueprintResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprints.")
		return
	}
	var state blueprintResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := state.Identifier.ValueString()
	err := r.client.DeleteBlueprintRecord(ctx, identifier)
	if err == nil || errors.Is(err, portclient.ErrNotFound) {
		return
	}
	var apiErr *portclient.BlueprintAPIError
	if errors.As(err, &apiErr) && blueprintHasDependents(apiErr) {
		resp.Diagnostics.AddError(blueprintSummary("Deleting", identifier),
			fmt.Sprintf("The blueprint still has entities, so Port refused to delete it (%s). Terraform never deletes entities. "+
				"Delete them first, for example with port_entity or in the Port UI, then destroy the blueprint.", apiErr.Error()))
		return
	}
	blueprintWriteDiagnostics(&resp.Diagnostics, blueprintSummary("Deleting", identifier), err, "")
}

// ImportState accepts the blueprint identifier, or a resource identity (Terraform 1.12+).
func (r *blueprintResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identifier := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity blueprintIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	}
	if identifier == "" {
		resp.Diagnostics.AddError("Invalid import ID", "expected the blueprint identifier, got an empty ID")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(setBlueprintIdentity(ctx, resp.Identity, types.StringValue(identifier))...)
}

func setBlueprintIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, identifier types.String) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, blueprintIdentityModel{Identifier: identifier})
}

// blueprintUnsupportedDetail explains a change Port's PATCH cannot make. A nested field of a schema, relation,
// mirror or calculation definition is removed by removing the whole key (which deletes its values on every entity)
// and adding it again in a later apply. ownership and changelog_destination are single top-level documents, so for
// them the only path is to replace the blueprint.
func blueprintUnsupportedDetail(change string) string {
	if strings.HasPrefix(change, "changelog_destination:") {
		return "Port cannot remove a changelog destination once it is set. Keep changelog_destination and change its url, agent or type values in place " +
			"(type WEBHOOK or KAFKA, with the keys that type allows), or replace the blueprint with `terraform apply -replace=port_blueprint.<name>` " +
			"(replacing deletes the blueprint and its entities)."
	}
	if strings.HasPrefix(change, "ownership.") {
		return fmt.Sprintf("%s was removed from the configuration, but Port's PATCH rejects a null for a nested field, so ownership cannot go from "+
			"type Inherited to type Direct (it would drop path). Change path or title in place, or replace the blueprint with "+
			"`terraform apply -replace=port_blueprint.<name>` (replacing deletes the blueprint and its entities).", change)
	}
	if strings.HasPrefix(change, "changelogDestination.") {
		return fmt.Sprintf("%s was removed from the configuration, but Port's PATCH rejects a null for a nested field, so changelog_destination "+
			"cannot switch between WEBHOOK and KAFKA or lose url or agent. Change url or agent values in place, or replace the blueprint with "+
			"`terraform apply -replace=port_blueprint.<name>` (replacing deletes the blueprint and its entities).", change)
	}
	if name, isRequired := strings.CutPrefix(change, "schema.required."); isRequired {
		return fmt.Sprintf("Property %q was removed from the required list of the schema, but Port's PATCH keeps the required entries "+
			"it already has (an empty or shorter list changes nothing). Keep %q in required, or remove the property itself "+
			"(removing a property deletes its values on every entity).", name, name)
	}
	return fmt.Sprintf("%s was removed from the configuration, but Port's PATCH cannot remove a nested field other than a "+
		"title, description or icon. Set the field to a new value, or remove the whole key and add it again in a later apply "+
		"(removing a property deletes its values on every entity).", change)
}

func blueprintSummary(action, identifier string) string {
	return fmt.Sprintf("%s port_blueprint (%s)", action, identifier)
}

func blueprintCreateHint(identifier string) string {
	return fmt.Sprintf("If the blueprint already exists, import it instead: terraform import port_blueprint.<name> %s", identifier)
}

// blueprintHasDependents reports Port's refusal to delete a blueprint that still has entities (2.x matched the
// same text).
func blueprintHasDependents(apiErr *portclient.BlueprintAPIError) bool {
	text := strings.ToLower(apiErr.Code + " " + apiErr.Message)
	return strings.Contains(text, "has_dependents") || strings.Contains(text, "dependents") ||
		strings.Contains(text, "has entities") || strings.Contains(text, "existing entities")
}

// blueprintReportConflicts adds an attribute error for each configured key that Port already holds and this
// resource does not own. With force the keys are adopted instead. It reports whether it added an error.
func blueprintReportConflicts(diags *diag.Diagnostics, summary, identifier string, keys []blueprintNewKey, current *portclient.BlueprintRecord, force bool) bool {
	conflict := false
	if force {
		return conflict
	}
	for _, key := range keys {
		if !blueprintHasKey(current, key) {
			continue
		}
		conflict = true
		attribute, noun, owner := blueprintKeyKind(key.Kind)
		diags.AddAttributeError(path.Root(attribute), summary,
			fmt.Sprintf("The %s %q already exists on blueprint %q and is not managed by this resource. %s "+
				"To adopt it, set force = true, or remove it from the other owner and apply again.", noun, key.Key, identifier, owner))
	}
	return conflict
}

func blueprintKeyKind(kind blueprintDocument) (attribute, noun, owner string) {
	switch kind {
	case blueprintRelationsKind:
		return "relations", "relation", "It may be managed by port_blueprint_relation or another tool."
	case blueprintMirrorKind:
		return "mirror_properties", "mirror property", "Another tool owns it."
	case blueprintCalculationKind:
		return "calculation_properties", "calculation property", "Another tool owns it."
	case blueprintSchemaKind, blueprintAggregationKind, blueprintOwnershipKind, blueprintChangelogKind:
		return "schema", "property", "Another tool owns it."
	default:
		panic(fmt.Sprintf("unhandled blueprint document kind %q", kind))
	}
}

// blueprintWriteDiagnostics maps a failed call to diagnostics. Input errors (400, 404, 422) name the attribute they
// most likely concern; authentication, rate-limit and server errors are resource-level.
func blueprintWriteDiagnostics(diags *diag.Diagnostics, summary string, err error, hint string) {
	var apiErr *portclient.BlueprintAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, err.Error())
		return
	}
	switch apiErr.StatusCode {
	case http.StatusConflict:
		diags.AddAttributeError(path.Root("identifier"), summary, strings.TrimSpace(apiErr.Error()+" "+hint))
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		detail := apiErr.Error()
		if hint != "" && blueprintLooksLikeExisting(apiErr) {
			detail += " " + hint
		}
		diags.AddAttributeError(blueprintErrorPath(apiErr), summary, detail)
	default:
		diags.AddError(summary, apiErr.Error())
	}
}

func blueprintLooksLikeExisting(apiErr *portclient.BlueprintAPIError) bool {
	return strings.Contains(strings.ToLower(apiErr.Message), "already exist")
}

func blueprintErrorPath(apiErr *portclient.BlueprintAPIError) path.Path {
	lower := strings.ToLower(apiErr.Message)
	switch {
	case blueprintLooksLikeExisting(apiErr):
		return path.Root("identifier")
	case strings.Contains(lower, "relation"):
		return path.Root("relations")
	case strings.Contains(lower, "mirror"):
		return path.Root("mirror_properties")
	case strings.Contains(lower, "calculation"):
		return path.Root("calculation_properties")
	case strings.Contains(lower, "ownership"):
		return path.Root("ownership")
	case strings.Contains(lower, "changelog"):
		return path.Root("changelog_destination")
	case strings.Contains(lower, "title"):
		return path.Root("title")
	case strings.Contains(lower, "description"):
		return path.Root("description")
	case strings.Contains(lower, "icon"):
		return path.Root("icon")
	}
	return path.Root("schema")
}
