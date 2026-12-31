// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*entityResource)(nil)
	_ resource.ResourceWithConfigure   = (*entityResource)(nil)
	_ resource.ResourceWithImportState = (*entityResource)(nil)
	_ resource.ResourceWithIdentity    = (*entityResource)(nil)
)

func init() {
	framework.RegisterResource("port_entity", NewEntityResource)
}

// NewEntityResource returns the port_entity resource.
func NewEntityResource() resource.Resource { return &entityResource{} }

type entityResource struct {
	client *portclient.Client
}

func (r *entityResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_entity"
}

func (r *entityResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = entityResourceSchema()
}

func (r *entityResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = entityIdentitySchema()
}

func (r *entityResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = entityProviderClient(req.ProviderData, &resp.Diagnostics)
}

// entityProviderClient extracts the Port client from the provider data of a resource, data source or list resource.
func entityProviderClient(providerData any, diags *diag.Diagnostics) *portclient.Client {
	var configured resource.ConfigureResponse
	c := framework.ResourceClient(resource.ConfigureRequest{ProviderData: providerData}, &configured)
	diags.Append(configured.Diagnostics...)
	return c
}

func (r *entityResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with client_id and client_secret or a token before managing entities.")
		return false
	}
	return true
}

func entityWriteOptions(plan entityModel) portclient.EntityWriteOptions {
	return portclient.EntityWriteOptions{
		RunID:                        plan.RunID.ValueString(),
		CreateMissingRelatedEntities: plan.CreateMissingRelatedEntities.ValueBool(),
	}
}

// entityImportHint is the command that adopts an existing entity.
func entityImportHint(blueprint, identifier string) string {
	return fmt.Sprintf("terraform import port_entity.<name> '%s,%s' (or an import block with identity = { blueprint = %q, identifier = %q })", blueprint, identifier, blueprint, identifier)
}

// entityWriteError reports a failed write. A 400 or 422 is attributed to the one attribute the request
// carried, or listed with all of them; nothing is matched by name.
func entityWriteError(diags *diag.Diagnostics, summary string, sent []string, err error) {
	var apiErr *portclient.EntityAPIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusUnprocessableEntity) {
		if len(sent) == 1 {
			diags.AddAttributeError(path.Root(sent[0]), summary, apiErr.Error())
			return
		}
		diags.AddError(summary, fmt.Sprintf("Port rejected the request. Attributes sent: %s. %s", strings.Join(sent, ", "), apiErr.Error()))
		return
	}
	diags.AddError(summary, err.Error())
}

func (r *entityResource) saveCreated(ctx context.Context, resp *resource.CreateResponse, state entityModel, owned entityOwned) {
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(entitySetIdentity(ctx, resp.Identity, state.Blueprint.ValueString(), state.Identifier.ValueString())...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, entityOwnedKey, entityEncodeOwned(owned))...)
}

func (r *entityResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan entityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, sent, diags := entityCreateBody(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint := plan.Blueprint.ValueString()
	owned := entityOwnedFromPlan(plan)

	created, err := r.client.CreateEntity(ctx, blueprint, body, entityWriteOptions(plan))
	if err != nil {
		r.createFailed(ctx, resp, plan, owned, sent, err)
		return
	}
	state, diags := entityWrittenModel(ctx, plan, created)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	entityAwaitSettled(ctx, r.client, blueprint, state.Identifier.ValueString(), entitySettledAs(ctx, state, owned))
	r.saveCreated(ctx, resp, state, owned)
}

// createFailed maps a failed create to a diagnostic and, when Port accepted the create, to the state that
// keeps the entity tracked. It never sends the create again and never adopts an entity it did not confirm.
func (r *entityResource) createFailed(ctx context.Context, resp *resource.CreateResponse, plan entityModel, owned entityOwned, sent []string, err error) {
	blueprint := plan.Blueprint.ValueString()
	identifier := plan.Identifier.ValueString()

	var unusable *portclient.EntityUnusableResponseError
	if errors.As(err, &unusable) {
		// Port accepted the create (2xx) but the response cannot be used.
		if plan.Identifier.IsNull() || plan.Identifier.IsUnknown() {
			resp.Diagnostics.AddError("Creating port_entity: the created entity is not tracked",
				fmt.Sprintf("Port accepted the create in blueprint %q but its response could not be used, and no identifier was configured, so the entity cannot be found. "+
					"It may exist in Port: look for it and import it with %s, or delete it. %s", blueprint, entityImportHint(blueprint, "<identifier>"), err))
			return
		}
		if got, getErr := r.client.GetEntity(ctx, blueprint, identifier); getErr == nil && got.Identifier == identifier {
			state, diags := entityWrittenModel(ctx, plan, got)
			resp.Diagnostics.Append(diags...)
			if !resp.Diagnostics.HasError() {
				r.saveCreated(ctx, resp, state, owned)
			}
			return
		}
		r.saveCreated(ctx, resp, entityMinimalModel(plan), owned)
		resp.Diagnostics.AddError("Creating port_entity: the response could not be used",
			fmt.Sprintf("Port accepted the create of entity %q in blueprint %q, but its response could not be used and reading it back failed. "+
				"The entity is recorded as tainted; run terraform apply again to replace it. %s", identifier, blueprint, err))
		return
	}

	switch {
	case errors.Is(err, portclient.ErrConflict):
		resp.Diagnostics.AddError("port_entity already exists",
			fmt.Sprintf("Entity %q already exists in blueprint %q, so it was not overwritten. Import it instead: %s. %s", identifier, blueprint, entityImportHint(blueprint, identifier), err))
	case errors.Is(err, portclient.ErrNotFound):
		entityCreateNotFound(&resp.Diagnostics, blueprint, sent, err)
	case portclient.EntityOutcomeUncertain(err):
		resp.Diagnostics.AddError("Creating port_entity: the outcome is unknown",
			fmt.Sprintf("The create request was sent once and failed without a confirmed answer, so the entity may have been created in blueprint %q. It was not sent again and no existing entity was adopted. "+
				"Check Port for the entity; if it exists and is yours, import it with %s, otherwise apply again. %s", blueprint, entityImportHint(blueprint, "<identifier>"), err))
	default:
		entityWriteError(&resp.Diagnostics, "Creating port_entity", sent, err)
	}
}

// entityMissingObject matches the message Port gives when an entity that the request refers to (a team in
// the _team blueprint, or the target of a relation) does not exist.
var entityMissingObject = regexp.MustCompile(`(?i)entity with identifier "([^"]*)" does not exist in the blueprint "([^"]*)"`)

// entityCreateNotFound reports a 404 on create. Port answers 404 for the blueprint, but also for a team or a
// relation target that does not exist, so the message decides what is reported as missing.
func entityCreateNotFound(diags *diag.Diagnostics, blueprint string, sent []string, err error) {
	var apiErr *portclient.EntityAPIError
	message := err.Error()
	if errors.As(err, &apiErr) {
		message = apiErr.Message
	}
	if m := entityMissingObject.FindStringSubmatch(message); m != nil {
		missing, inBlueprint := m[1], m[2]
		if inBlueprint == "_team" {
			diags.AddAttributeError(path.Root("teams"), "Team not found",
				fmt.Sprintf("Port has no team entity %q in the _team blueprint. Create the team first, or use the identifier of an existing team. %s", missing, err))
			return
		}
		summary := fmt.Sprintf("Entity %q not found in blueprint %q", missing, inBlueprint)
		detail := fmt.Sprintf("The entity %q that port_entity refers to does not exist in blueprint %q. The blueprint of this port_entity (%q) was found. %s", missing, inBlueprint, blueprint, err)
		for _, name := range sent {
			if name == "relations" {
				diags.AddAttributeError(path.Root("relations"), summary, detail)
				return
			}
		}
		diags.AddError(summary, detail)
		return
	}
	if strings.Contains(message, fmt.Sprintf("%q", blueprint)) || strings.Contains(message, "'"+blueprint+"'") {
		diags.AddAttributeError(path.Root("blueprint"), "Blueprint not found", fmt.Sprintf("Port has no blueprint %q. %s", blueprint, err))
		return
	}
	diags.AddError("Creating port_entity: Port answered not found",
		fmt.Sprintf("Port answered HTTP 404 and its message does not name blueprint %q, so the blueprint is not reported missing. %s", blueprint, err))
}

func (r *entityResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state entityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint, identifier := state.Blueprint.ValueString(), state.Identifier.ValueString()

	got, err := r.client.GetEntity(ctx, blueprint, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.Append(entitySetIdentity(ctx, resp.Identity, blueprint, identifier)...)
		resp.Diagnostics.AddWarning("port_entity not found",
			fmt.Sprintf("Entity %q in blueprint %q no longer exists in Port and is removed from state.", identifier, blueprint))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_entity %s/%s", blueprint, identifier), err.Error())
		return
	}

	owned, diags := entityReadOwned(ctx, resp.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	values := flattenEntity(got)
	var next entityModel
	if owned == nil {
		next, diags = entityImportModel(ctx, values, state)
	} else {
		next, diags = entityOwnedModel(ctx, values, state, *owned)
	}
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(entitySetIdentity(ctx, resp.Identity, blueprint, identifier)...)
}

func (r *entityResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan, state entityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	previous, diags := entityReadOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint, identifier := state.Blueprint.ValueString(), state.Identifier.ValueString()
	plan.Identifier = state.Identifier
	configured := entityOwnedFromPlan(plan)

	body, sent, diags := entityUpdateBody(ctx, plan, state, previous)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	next := plan
	if len(body) > 0 {
		updated, err := r.client.PatchEntity(ctx, blueprint, identifier, body, entityWriteOptions(plan))
		if err != nil {
			if portclient.EntityOutcomeUncertain(err) {
				// The write may have been applied: remember everything it could have touched, keep the prior state.
				merged := configured
				if previous != nil {
					merged = entityOwnedUnion(*previous, configured)
				}
				resp.Diagnostics.Append(resp.Private.SetKey(ctx, entityOwnedKey, entityEncodeOwned(merged))...)
			}
			entityWriteError(&resp.Diagnostics, fmt.Sprintf("Updating port_entity %s/%s", blueprint, identifier), sent, err)
			return
		}
		next, diags = entityWrittenModel(ctx, plan, updated)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		entityAwaitSettled(ctx, r.client, blueprint, identifier, entitySettledAs(ctx, next, configured))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(entitySetIdentity(ctx, resp.Identity, blueprint, identifier)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, entityOwnedKey, entityEncodeOwned(configured))...)
}

func (r *entityResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state entityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	blueprint, identifier := state.Blueprint.ValueString(), state.Identifier.ValueString()
	err := r.client.DeleteEntity(ctx, blueprint, identifier, state.RunID.ValueString())
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(fmt.Sprintf("Deleting port_entity %s/%s", blueprint, identifier), err.Error())
		return
	}
	entityAwaitGone(ctx, r.client, blueprint, identifier)
}

func (r *entityResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var blueprint, identifier string
	if req.Identity != nil && !req.Identity.Raw.IsFullyNull() {
		var identity entityIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		blueprint, identifier = identity.Blueprint.ValueString(), identity.Identifier.ValueString()
		if problem := entityBlueprintProblem(blueprint, false); problem != "" {
			resp.Diagnostics.AddAttributeError(path.Root("blueprint"), "Invalid import identity", problem)
		}
		if problem := entityIdentifierProblem(identifier); problem != "" {
			resp.Diagnostics.AddAttributeError(path.Root("identifier"), "Invalid import identity", problem)
		}
		if resp.Diagnostics.HasError() {
			return
		}
	} else {
		var err error
		if blueprint, identifier, err = entityParseImportID(req.ID); err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("blueprint"), types.StringValue(blueprint))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), types.StringValue(identifier))...)
	resp.Diagnostics.Append(entitySetIdentity(ctx, resp.Identity, blueprint, identifier)...)
}
