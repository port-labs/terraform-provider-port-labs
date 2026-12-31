// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*actionPermissionsResource)(nil)
	_ resource.ResourceWithConfigure   = (*actionPermissionsResource)(nil)
	_ resource.ResourceWithImportState = (*actionPermissionsResource)(nil)
	_ resource.ResourceWithIdentity    = (*actionPermissionsResource)(nil)
)

type actionPermissionsIdentity struct {
	ActionIdentifier types.String `tfsdk:"action_identifier"`
}

type actionPermissionsResource struct {
	client *portclient.Client
}

// NewActionPermissionsResource returns the port_action_permissions resource.
func NewActionPermissionsResource() resource.Resource { return &actionPermissionsResource{} }

func init() {
	framework.RegisterResource("port_action_permissions", NewActionPermissionsResource)
	framework.RegisterDataSource("port_action_permissions", NewActionPermissionsDataSource)
}

func (r *actionPermissionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_action_permissions"
}

func (r *actionPermissionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = actionPermissionsResourceSchema()
}

func (r *actionPermissionsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = actionPermissionsIdentitySchema()
}

func (r *actionPermissionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *actionPermissionsResource) notConfigured(diags *diag.Diagnostics) bool {
	if r.client != nil {
		return false
	}
	diags.AddError("Port client not configured", "Configure the provider before managing action permissions.")
	return true
}

// actionPermissionsAddAPIError turns an API error into a diagnostic. patch is nil for a read.
func actionPermissionsAddAPIError(diags *diag.Diagnostics, action, id string, patch *portclient.ActionPermissionsPatch, err error) {
	if errors.Is(err, portclient.ErrNotFound) {
		if patch != nil && actionPermissionsPatchHasTeams(*patch) {
			// Port answers 404 for a team it cannot resolve, and it resolves a team by the identifier of its
			// _team entity, not by the team name.
			diags.AddAttributeError(path.Root("action_identifier"), "Action or team not found",
				fmt.Sprintf("Port has no action %q, or the action is not visible to this provider's credentials, or a team in the permissions is not a team identifier. "+
					"Teams are matched by the identifier of their _team entity, which can differ from the team name (a team named my-team can have the identifier my_team): %s", id, err))
			return
		}
		diags.AddAttributeError(path.Root("action_identifier"), "Action not found",
			fmt.Sprintf("Port has no action %q, or the action is not visible to this provider's credentials: %s", id, err))
		return
	}
	var apiErr *portclient.ActionPermissionsError
	if errors.As(err, &apiErr) && patch != nil {
		switch apiErr.StatusCode {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			detail := fmt.Sprintf("Port rejected the permissions of action %q: %s", id, apiErr)
			switch {
			case patch.Execute != nil && !isEmptyActionPermissionsSidePatch(patch.Execute):
				diags.AddAttributeError(path.Root("execute"), "Invalid action permissions", detail+" Keys sent: "+strings.Join(actionPermissionsSentKeys(*patch), ", ")+".")
			case patch.Approve != nil && !isEmptyActionPermissionsSidePatch(patch.Approve):
				diags.AddAttributeError(path.Root("approve"), "Invalid action permissions", detail+" Keys sent: "+strings.Join(actionPermissionsSentKeys(*patch), ", ")+".")
			default:
				diags.AddError("Invalid action permissions", detail)
			}
			return
		}
	}
	diags.AddError(action, fmt.Sprintf("Action %q: %s", id, err))
}

func actionPermissionsPatchHasTeams(patch portclient.ActionPermissionsPatch) bool {
	return (patch.Execute != nil && patch.Execute.Teams != nil) || (patch.Approve != nil && patch.Approve.Teams != nil)
}

func isEmptyActionPermissionsSidePatch(side *portclient.ActionPermissionsSidePatch) bool {
	return side.Users == nil && side.Roles == nil && side.Teams == nil && side.OwnedByTeam == nil && side.Policy == nil
}

// actionPermissionsReadBackAttempts and actionPermissionsReadBackWait bound the wait for the permissions Port reads
// back after a write. Port serves one object from several services that catch up at different times, so a read right
// after a successful write can still return the previous values.
const actionPermissionsReadBackAttempts = 6

var actionPermissionsReadBackWait = 500 * time.Millisecond

// actionPermissionsSettle reads the permissions again, up to actionPermissionsReadBackAttempts times in total, while
// a configured key differs from what Port returns (a stale read). It returns the last read; the caller still reports
// a difference that remains. A failing read stops the wait and keeps the last answer.
func actionPermissionsSettle(ctx context.Context, plan actionPermissionsResourceModel, owned actionPermissionsOwned, permissions *portclient.ActionPermissions,
	read func(context.Context) (*portclient.ActionPermissions, error)) *portclient.ActionPermissions {
	for attempt := 1; attempt < actionPermissionsReadBackAttempts; attempt++ {
		state := actionPermissionsResourceModel{ID: plan.ActionIdentifier, ActionIdentifier: plan.ActionIdentifier}
		state.Execute, state.Approve = flattenActionPermissions(permissions, owned)
		if !actionPermissionsMismatches(ctx, plan, state).HasError() {
			return permissions
		}
		select {
		case <-ctx.Done():
			return permissions
		case <-time.After(time.Duration(attempt) * actionPermissionsReadBackWait):
		}
		next, err := read(ctx)
		if err != nil {
			return permissions
		}
		permissions = next
	}
	return permissions
}

func (r *actionPermissionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan actionPermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.ActionIdentifier.ValueString()
	patch, diags := actionPermissionsBuildPatch(ctx, plan, nil, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	tflog.Debug(ctx, "Creating port_action_permissions", map[string]any{"action_identifier": id})
	written := !patch.Empty()
	if written {
		// Read-modify-write: the body carries each side whole, so that a write cannot clear a key it does not name.
		held, err := r.client.GetActionPermissionsOnCreate(ctx, id)
		if err != nil {
			actionPermissionsAddAPIError(&resp.Diagnostics, "Creating port_action_permissions ("+id+")", id, nil, err)
			return
		}
		patch, diags = actionPermissionsCompletePatch(ctx, plan, patch, held)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		if err := r.client.PatchActionPermissionsOnCreate(ctx, id, patch); err != nil {
			actionPermissionsAddAPIError(&resp.Diagnostics, "Creating port_action_permissions ("+id+")", id, &patch, err)
			return
		}
	}
	owned := actionPermissionsOwnedFromModel(plan)
	permissions, err := r.client.GetActionPermissionsOnCreate(ctx, id)
	if err != nil {
		actionPermissionsAddAPIError(&resp.Diagnostics, "Creating port_action_permissions ("+id+")", id, nil, err)
		if written {
			// The write succeeded: track the object so that the next run can refresh it (tainted).
			state := plan
			state.ID = plan.ActionIdentifier
			resp.Diagnostics.Append(actionPermissionsWriteOwned(ctx, resp.Private, owned)...)
			resp.Diagnostics.Append(resp.Identity.Set(ctx, &actionPermissionsIdentity{ActionIdentifier: plan.ActionIdentifier})...)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		}
		return
	}
	if written {
		permissions = actionPermissionsSettle(ctx, plan, owned, permissions, func(c context.Context) (*portclient.ActionPermissions, error) {
			return r.client.GetActionPermissions(c, id)
		})
	}
	state := actionPermissionsResourceModel{ID: plan.ActionIdentifier, ActionIdentifier: plan.ActionIdentifier}
	state.Execute, state.Approve = flattenActionPermissions(permissions, owned)
	resp.Diagnostics.Append(actionPermissionsWriteOwned(ctx, resp.Private, owned)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &actionPermissionsIdentity{ActionIdentifier: plan.ActionIdentifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(actionPermissionsMismatches(ctx, plan, state)...)
}

func (r *actionPermissionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var state actionPermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	record, diags := actionPermissionsReadOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ActionIdentifier.ValueString()
	// Keep the identity before a possible removal of the state.
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &actionPermissionsIdentity{ActionIdentifier: state.ActionIdentifier})...)
	tflog.Debug(ctx, "Reading port_action_permissions", map[string]any{"action_identifier": id})
	permissions, err := r.client.GetActionPermissions(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Action not found",
			fmt.Sprintf("The action %q of port_action_permissions no longer exists in Port. The resource is removed from state.", id))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading port_action_permissions ("+id+")", fmt.Sprintf("Action %q: %s", id, err))
		return
	}
	stored := actionPermissionsStoredKeys(record, state)
	state.ID = state.ActionIdentifier
	state.Execute, state.Approve = flattenActionPermissions(permissions, stored)
	if record == nil {
		// An import read stores every key but owns none, until the first apply.
		resp.Diagnostics.Append(actionPermissionsWriteOwned(ctx, resp.Private, actionPermissionsOwned{})...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *actionPermissionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan, prior actionPermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	priorRecord, diags := actionPermissionsReadOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	// An error before the write leaves the prior state and the prior record in place. Terraform would
	// otherwise take the planned state, because the response starts from it.
	written := false
	defer func() {
		if !resp.Diagnostics.HasError() || written {
			return
		}
		resp.State = req.State
		if priorRecord != nil {
			resp.Diagnostics.Append(actionPermissionsWriteOwned(ctx, resp.Private, *priorRecord)...)
		}
	}()
	if resp.Diagnostics.HasError() {
		return
	}

	id := plan.ActionIdentifier.ValueString()
	patch, diags := actionPermissionsBuildPatch(ctx, plan, &prior, priorRecord)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	tflog.Debug(ctx, "Updating port_action_permissions", map[string]any{"action_identifier": id})
	if !patch.Empty() {
		// Read-modify-write: the body carries each side whole, so that a write cannot clear a key it does not name.
		held, err := r.client.GetActionPermissions(ctx, id)
		if err != nil {
			actionPermissionsAddAPIError(&resp.Diagnostics, "Updating port_action_permissions ("+id+")", id, nil, err)
			return
		}
		patch, diags = actionPermissionsCompletePatch(ctx, plan, patch, held)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		if err := r.client.PatchActionPermissions(ctx, id, patch); err != nil {
			actionPermissionsAddAPIError(&resp.Diagnostics, "Updating port_action_permissions ("+id+")", id, &patch, err)
			return
		}
		written = true
	}
	owned := actionPermissionsOwnedFromModel(plan)
	permissions, err := r.client.GetActionPermissions(ctx, id)
	if err != nil {
		actionPermissionsAddAPIError(&resp.Diagnostics, "Updating port_action_permissions ("+id+")", id, nil, err)
		if written {
			state := plan
			state.ID = prior.ID
			resp.Diagnostics.Append(actionPermissionsWriteOwned(ctx, resp.Private, owned)...)
			resp.Diagnostics.Append(resp.Identity.Set(ctx, &actionPermissionsIdentity{ActionIdentifier: plan.ActionIdentifier})...)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		}
		return
	}
	if !patch.Empty() {
		permissions = actionPermissionsSettle(ctx, plan, owned, permissions, func(c context.Context) (*portclient.ActionPermissions, error) {
			return r.client.GetActionPermissions(c, id)
		})
	}
	written = true
	state := actionPermissionsResourceModel{ID: prior.ID, ActionIdentifier: plan.ActionIdentifier}
	state.Execute, state.Approve = flattenActionPermissions(permissions, owned)
	resp.Diagnostics.Append(actionPermissionsWriteOwned(ctx, resp.Private, owned)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &actionPermissionsIdentity{ActionIdentifier: plan.ActionIdentifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(actionPermissionsMismatches(ctx, plan, state)...)
}

// Delete sends nothing: the API can neither delete nor reset action permissions, so the values as last applied
// stay in Port and the user is told. The framework removes the state; a missing action is a success.
func (r *actionPermissionsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state actionPermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	detail := fmt.Sprintf("The permissions of action %q stay in Port as they were last applied: the Port API cannot delete or reset action permissions.", state.ActionIdentifier.ValueString())
	if keys := actionPermissionsStateKeys(state); len(keys) > 0 {
		detail += " Keys managed by this resource: " + strings.Join(keys, ", ") + "."
	}
	resp.Diagnostics.AddWarning("Action permissions remain in Port", detail)
}

// actionPermissionsStateKeys names the keys a state holds, as side.attribute paths, for the destroy warning.
func actionPermissionsStateKeys(state actionPermissionsResourceModel) []string {
	var out []string
	for _, name := range actionPermissionsSideNames {
		for _, key := range state.side(name).setKeys(name) {
			out = append(out, name+"."+actionPermissionsAttributeName(key))
		}
	}
	return out
}

func (r *actionPermissionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identifier types.String
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("action_identifier"), &identifier)...)
		if resp.Diagnostics.HasError() {
			return
		}
	} else {
		identifier = types.StringValue(req.ID)
	}
	if identifier.IsNull() || identifier.IsUnknown() || !validActionPermissionsIdentifier(identifier.ValueString()) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected an action identifier of letters, digits and the characters @ _ . + : = - such as `example-action`, got %q.", identifier.ValueString()))
		return
	}
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("action_identifier"), path.Root("action_identifier"), req, resp)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identifier)...)
}
