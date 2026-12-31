// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*blueprintRelationResource)(nil)
	_ resource.ResourceWithConfigure   = (*blueprintRelationResource)(nil)
	_ resource.ResourceWithImportState = (*blueprintRelationResource)(nil)
	_ resource.ResourceWithIdentity    = (*blueprintRelationResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*blueprintRelationResource)(nil)

	_ resource.ResourceWithValidateConfig = (*blueprintRelationResource)(nil)
)

func init() {
	framework.RegisterResource("port_blueprint_relation", NewBlueprintRelationResource)
}

// NewBlueprintRelationResource returns the port_blueprint_relation resource.
func NewBlueprintRelationResource() resource.Resource {
	return &blueprintRelationResource{}
}

type blueprintRelationResource struct {
	client *portclient.Client
}

func (r *blueprintRelationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint_relation"
}

func (r *blueprintRelationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = blueprintRelationResourceSchema()
}

func (r *blueprintRelationResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = blueprintRelationIdentitySchema()
}

// ValidateConfig rejects many = true together with required = true: Port answers 422 invalid_many_and_required_true
// on every write (the API spec does not declare it), so the error belongs at plan time.
func (r *blueprintRelationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var many, required types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("many"), &many)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("required"), &required)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if many.ValueBool() && required.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("required"), "Invalid Attribute Combination",
			"`required` cannot be true when `many` is true: Port rejects a required relation that allows several targets.")
	}
}

func (r *blueprintRelationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// ModifyPlan records the one owned key in private state. After an import private state is empty, so the
// first plan with a configuration is what makes `identifier` owned; nothing else is ever owned.
func (r *blueprintRelationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || resp.Private == nil {
		return
	}
	var identifier types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("identifier"), &identifier)...)
	if resp.Diagnostics.HasError() || identifier.IsNull() || identifier.IsUnknown() {
		return
	}
	var recorded string
	if req.Private != nil {
		owned, ownedDiags := readBlueprintRelationOwnership(ctx, req.Private)
		resp.Diagnostics.Append(ownedDiags...)
		recorded = owned
	}
	if recorded == identifier.ValueString() {
		return
	}
	resp.Diagnostics.Append(writeBlueprintRelationOwnership(ctx, resp.Private, identifier.ValueString())...)
}

func (r *blueprintRelationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprint relations.")
		return
	}

	var plan blueprintRelationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	blueprint := plan.Blueprint.ValueString()
	identifier := plan.Identifier.ValueString()
	summary := blueprintRelationSummary("Creating", plan.Blueprint, plan.Identifier)

	_, err := r.client.GetBlueprintRelation(ctx, blueprint, identifier)
	var missing *portclient.BlueprintRelationNotFoundError
	switch {
	case err == nil && !plan.Force.ValueBool():
		resp.Diagnostics.AddAttributeError(path.Root("identifier"), summary,
			fmt.Sprintf("Relation %q already exists on blueprint %q. Import it instead: terraform import port_blueprint_relation.<name> %s. "+
				"Set force = true to take it over.", identifier, blueprint, blueprintRelationImportID(blueprint, identifier)))
		return
	case errors.As(err, &missing) && missing.BlueprintMissing:
		resp.Diagnostics.AddAttributeError(path.Root("blueprint"), summary, missing.Error())
		return
	case err != nil && !errors.Is(err, portclient.ErrNotFound):
		blueprintRelationWriteDiagnostics(&resp.Diagnostics, summary, err)
		return
	}

	relation, err := r.client.SetBlueprintRelation(ctx, blueprint, identifier, expandBlueprintRelation(plan, blueprintRelationResourceModel{}))
	if err != nil {
		// Port can store the relation and still answer 5xx. The conflict check above proved the key was
		// absent, so a key found by one GET now was written by this call: adopt it. The PATCH is never re-sent.
		adopted, ok := r.adoptRelationAfterServerError(ctx, blueprint, identifier, err)
		if !ok {
			blueprintRelationWriteDiagnostics(&resp.Diagnostics, summary, err)
			return
		}
		relation = adopted
	}

	state := plan
	state.applyValues(blueprintRelationValuesFrom(relation))
	if resp.Private != nil {
		resp.Diagnostics.Append(writeBlueprintRelationOwnership(ctx, resp.Private, identifier)...)
	}
	resp.Diagnostics.Append(setBlueprintRelationIdentity(ctx, resp.Identity, state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// adoptRelationAfterServerError returns the stored relation when a create PATCH failed with a 5xx but the
// relation exists afterwards. It reports false for any other error or when the key is absent.
func (r *blueprintRelationResource) adoptRelationAfterServerError(ctx context.Context, blueprint, identifier string, createErr error) (*portclient.BlueprintRelation, bool) {
	apiErr, isAPIError := asBlueprintRelationAPIError(createErr)
	if !isAPIError || apiErr.StatusCode < 500 {
		return nil, false
	}
	relation, err := r.client.GetBlueprintRelation(ctx, blueprint, identifier)
	if err != nil || relation == nil {
		return nil, false
	}
	return relation, true
}

func (r *blueprintRelationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprint relations.")
		return
	}

	var state blueprintRelationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	relation, err := r.client.GetBlueprintRelation(ctx, state.Blueprint.ValueString(), state.Identifier.ValueString())
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Blueprint relation not found",
			fmt.Sprintf("port_blueprint_relation %q on blueprint %q no longer exists and has been removed from state.",
				state.Identifier.ValueString(), state.Blueprint.ValueString()))
		resp.Diagnostics.Append(setBlueprintRelationIdentity(ctx, resp.Identity, state)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(blueprintRelationSummary("Reading", state.Blueprint, state.Identifier), err.Error())
		return
	}

	state.applyValues(blueprintRelationValuesFrom(relation))
	resp.Diagnostics.Append(setBlueprintRelationIdentity(ctx, resp.Identity, state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *blueprintRelationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprint relations.")
		return
	}

	var plan, prior blueprintRelationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input := expandBlueprintRelation(plan, prior)
	next := plan
	if blueprintRelationInputEqual(input, expandBlueprintRelation(prior, prior)) {
		// Only provider-only settings (force) changed: nothing Port stores differs, so no request is sent.
		next.applyValues(blueprintRelationValues{
			Target: prior.Target, Title: prior.Title, Description: prior.Description, Many: prior.Many, Required: prior.Required,
		})
	} else {
		summary := blueprintRelationSummary("Updating", prior.Blueprint, prior.Identifier)
		relation, err := r.client.SetBlueprintRelation(ctx, prior.Blueprint.ValueString(), prior.Identifier.ValueString(), input)
		if err != nil {
			blueprintRelationWriteDiagnostics(&resp.Diagnostics, summary, err)
			return
		}
		next.applyValues(blueprintRelationValuesFrom(relation))
	}
	if resp.Private != nil {
		resp.Diagnostics.Append(writeBlueprintRelationOwnership(ctx, resp.Private, prior.Identifier.ValueString())...)
	}
	resp.Diagnostics.Append(setBlueprintRelationIdentity(ctx, resp.Identity, next)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *blueprintRelationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprint relations.")
		return
	}

	var state blueprintRelationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.RemoveBlueprintRelation(ctx, state.Blueprint.ValueString(), state.Identifier.ValueString()); err != nil {
		resp.Diagnostics.AddError(blueprintRelationSummary("Deleting", state.Blueprint, state.Identifier), err.Error())
	}
}

// ImportState accepts `<blueprint>,<identifier>` or a resource identity with both attributes (Terraform 1.12+).
func (r *blueprintRelationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var blueprint, identifier string
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity blueprintRelationIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		blueprint = identity.Blueprint.ValueString()
		identifier = identity.Identifier.ValueString()
	} else {
		var err error
		blueprint, identifier, err = parseBlueprintRelationImportID(req.ID)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("blueprint"), blueprint)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, blueprintRelationIdentityModel{
			Blueprint:  types.StringValue(blueprint),
			Identifier: types.StringValue(identifier),
		})...)
	}
}

func setBlueprintRelationIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, model blueprintRelationResourceModel) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, blueprintRelationIdentityModel{
		Blueprint:  model.Blueprint,
		Identifier: model.Identifier,
	})
}
