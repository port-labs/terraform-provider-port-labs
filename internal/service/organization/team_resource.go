// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*teamResource)(nil)
	_ resource.ResourceWithConfigure   = (*teamResource)(nil)
	_ resource.ResourceWithImportState = (*teamResource)(nil)
	_ resource.ResourceWithIdentity    = (*teamResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*teamResource)(nil)
)

// NewTeamResource returns the port_team resource.
func NewTeamResource() resource.Resource {
	return &teamResource{}
}

func init() {
	framework.RegisterResource("port_team", NewTeamResource)
	framework.RegisterDataSource("port_team", NewTeamDataSource)
	framework.RegisterListResource("port_team", NewTeamListResource)
}

type teamResource struct {
	client *portclient.Client
}

func (r *teamResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team"
}

func (r *teamResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = teamResourceSchema()
}

func (r *teamResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = teamIdentitySchema()
}

func (r *teamResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// ModifyPlan warns about changes whose effect is easy to miss. It never changes a planned value.
func (r *teamResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state teamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Name.IsUnknown() && !state.Name.IsUnknown() && !plan.Name.Equal(state.Name) {
		resp.Diagnostics.AddAttributeWarning(path.Root("name"), "Changing name replaces the team",
			fmt.Sprintf("Changing name deletes team %q and creates %q. Its members and its _team entity are recreated.",
				state.Name.ValueString(), plan.Name.ValueString()))
	}
	if plan.Users.IsNull() && !state.Users.IsNull() {
		resp.Diagnostics.AddAttributeWarning(path.Root(teamUsersKey), "Members stay in Port",
			fmt.Sprintf("port_team %q no longer manages users. The current members stay in Port.", state.Name.ValueString()))
	}
}

func (r *teamResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing teams.")
		return
	}
	var plan teamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := plan.Name.ValueString()

	team, err := r.client.CreateTeam(ctx, teamCreateBody(plan))
	if err != nil {
		r.addCreateError(ctx, &resp.Diagnostics, name, err)
		return
	}

	usersOwned := !plan.Users.IsNull()
	state, diags := flattenTeam(team, usersOwned)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Name = plan.Name
	resp.Diagnostics.Append(teamSetIdentity(ctx, resp.Identity, name)...)
	resp.Diagnostics.Append(teamSetOwned(ctx, resp.Private, usersOwned)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// addCreateError explains a failed POST without assuming a status code. The POST is never repeated: one read-back GET
// tells whether the team exists. A team found after a 4xx or a 409 already existed, and one found after a 5xx or a
// transport error may have been created by this request or may be older. Either way it is never adopted, written to
// state, patched or deleted: the practitioner imports it.
func (r *teamResource) addCreateError(ctx context.Context, diags *diag.Diagnostics, name string, err error) {
	summary := fmt.Sprintf("Creating port_team (%s)", name)
	importHint := fmt.Sprintf("team %q already exists in Port; import it: terraform import port_team.<name> %q", name, name)

	var apiErr *portclient.TeamAPIError
	isAPI := errors.As(err, &apiErr)

	if errors.Is(err, portclient.ErrConflict) {
		diags.AddError(summary, importHint+"\n\n"+err.Error())
		return
	}
	if isAPI && apiErr.Status < 500 && apiErr.Status != http.StatusUnauthorized && apiErr.Status != http.StatusForbidden &&
		apiErr.Status != http.StatusTooManyRequests {
		if _, getErr := r.client.GetTeam(ctx, name); getErr == nil {
			diags.AddError(summary, importHint+"\n\n"+err.Error())
			return
		}
		teamAddAPIError(diags, summary, "create", err)
		return
	}
	if !isAPI || apiErr.Status >= 500 {
		if _, getErr := r.client.GetTeam(ctx, name); getErr == nil {
			diags.AddError(summary, fmt.Sprintf("the team may have been created by this request or exists already; inspect it and import it: "+
				"terraform import port_team.<name> %q\n\n%s", name, err.Error()))
			return
		}
	}
	teamAddAPIError(diags, summary, "create", err)
}

func (r *teamResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing teams.")
		return
	}
	var state teamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.Name.ValueString()

	usersOwned, present, diags := teamGetOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	team, err := r.client.GetTeam(ctx, name)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Team not found",
			fmt.Sprintf("port_team %q no longer exists in Port and was removed from state.", name))
		resp.Diagnostics.Append(teamSetIdentity(ctx, resp.Identity, name)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		teamAddAPIError(&resp.Diagnostics, fmt.Sprintf("Reading port_team (%s)", name), "read", err)
		return
	}

	// A team read after an import has no recorded ownership: store every member, as import verification needs.
	// Otherwise members are stored only when the configuration manages them.
	next, diags := flattenTeam(team, usersOwned || !present)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(teamSetIdentity(ctx, resp.Identity, next.Name.ValueString())...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *teamResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing teams.")
		return
	}
	var plan, state teamModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.Name.ValueString()
	summary := fmt.Sprintf("Updating port_team (%s)", name)

	wasOwned, _, diags := teamGetOwned(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	usersOwned := !plan.Users.IsNull()
	body, usersDropped := teamPatchBody(plan, state, wasOwned)
	if usersDropped {
		resp.Diagnostics.AddWarning("Members stay in Port",
			fmt.Sprintf("port_team %q no longer manages users; the current members stay in Port", name))
	}

	var team *portclient.Team
	var err error
	if len(body) == 0 {
		// Nothing to write: read the team, never copy the plan (updated_at is unknown in it).
		team, err = r.client.GetTeam(ctx, name)
	} else {
		team, err = r.client.PatchTeam(ctx, name, body)
	}
	if err != nil {
		teamAddAPIError(&resp.Diagnostics, summary, "update", err)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		resp.Diagnostics.Append(teamSetIdentity(ctx, resp.Identity, name)...)
		return
	}

	next, diags := flattenTeam(team, usersOwned)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	next.Name = plan.Name
	resp.Diagnostics.Append(teamSetIdentity(ctx, resp.Identity, name)...)
	resp.Diagnostics.Append(teamSetOwned(ctx, resp.Private, usersOwned)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// Delete removes only the team with one DELETE and no query string. Port keeps the team's _team entity when other
// objects depend on it, and the contract has no entity route, so the practitioner is told it may remain.
func (r *teamResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing teams.")
		return
	}
	var state teamModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.Name.ValueString()

	err := r.client.DeleteTeam(ctx, name)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		teamAddAPIError(&resp.Diagnostics, fmt.Sprintf("Deleting port_team (%s)", name), "delete", err)
		return
	}
	resp.Diagnostics.AddWarning("The _team entity may remain",
		fmt.Sprintf("Team %q was deleted. Port keeps the team's _team entity when other objects depend on it "+
			"(for example scorecard results); Terraform does not delete that entity or its dependents. Delete it in Port if it remains.", name))
}

// ImportState takes the team name from the import ID, or from the identity when one is given.
func (r *teamResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity teamIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		name = identity.Name.ValueString()
	}
	if !teamNamePattern.MatchString(name) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("expected a Port team name (%s), got %q", teamNameRuleMessage, name))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), types.StringValue(name))...)
	resp.Diagnostics.Append(teamSetIdentity(ctx, resp.Identity, name)...)
}
