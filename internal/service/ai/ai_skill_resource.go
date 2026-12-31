// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*aiSkillResource)(nil)
	_ resource.ResourceWithConfigure   = (*aiSkillResource)(nil)
	_ resource.ResourceWithImportState = (*aiSkillResource)(nil)
	_ resource.ResourceWithIdentity    = (*aiSkillResource)(nil)
)

func init() {
	framework.RegisterResource("port_ai_skill", NewAiSkillResource)
	framework.RegisterDataSource("port_ai_skill", NewAiSkillDataSource)
}

// NewAiSkillResource returns the port_ai_skill resource.
func NewAiSkillResource() resource.Resource {
	return &aiSkillResource{}
}

type aiSkillResource struct {
	client *portclient.Client
}

const aiSkillDefaultTimeout = 2 * time.Minute

func (r *aiSkillResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ai_skill"
}

func (r *aiSkillResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = aiSkillResourceSchema(ctx)
}

func (r *aiSkillResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = aiSkillIdentitySchema()
}

func (r *aiSkillResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// requireClient adds an error and returns false when the provider has no Port credentials.
func (r *aiSkillResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with Port credentials before managing AI skills.")
		return false
	}
	return true
}

// setAiSkillIdentity sets the resource identity to the AI skill identifier. Terraform versions without identity
// support pass a nil identity.
func setAiSkillIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, m *aiSkillModel, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}
	diags.Append(identity.Set(ctx, &aiSkillIdentityModel{Identifier: m.Identifier})...)
}

// aiSkillImportHint is the command that adopts an existing AI skill.
func aiSkillImportHint(identifier string) string {
	return fmt.Sprintf("terraform import port_ai_skill.<name> %s", identifier)
}

func (r *aiSkillResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan aiSkillModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := plan.Timeouts.Create(ctx, aiSkillDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, d := expandAiSkillCreate(ctx, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := plan.Identifier.ValueString()
	entity, err := r.client.CreateAISkill(ctx, body)
	if err != nil {
		r.addCreateError(ctx, &resp.Diagnostics, identifier, err)
		return
	}

	state := plan
	resp.Diagnostics.Append(flattenAiSkill(ctx, entity, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	setAiSkillIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// addCreateError explains a failed create. The create is sent once and never retried or adopted: an
// existing identifier (409, or another 4xx followed by one GET that finds it) gets an import hint, and an
// ambiguous failure says the AI skill may exist.
func (r *aiSkillResource) addCreateError(ctx context.Context, diags *diag.Diagnostics, identifier string, err error) {
	summary := fmt.Sprintf("Creating port_ai_skill (%s)", identifier)
	existsMessage := fmt.Sprintf("An AI skill with the identifier %q already exists in Port. Terraform did not change it. Import it instead: %s",
		identifier, aiSkillImportHint(identifier))

	if errors.Is(err, portclient.ErrConflict) {
		diags.AddError(summary, existsMessage+"\n\n"+err.Error())
		return
	}

	var apiErr *portclient.AISkillAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, err.Error()+fmt.Sprintf("\n\nThe request did not complete, so the AI skill %q may have been created. Check it in Port and import it if it exists: %s",
			identifier, aiSkillImportHint(identifier)))
		return
	}

	status := apiErr.StatusCode
	switch {
	case status >= http.StatusInternalServerError:
		diags.AddError(summary, err.Error()+fmt.Sprintf("\n\nPort did not confirm the request, so the AI skill %q may have been created. Check it in Port and import it if it exists: %s",
			identifier, aiSkillImportHint(identifier)))
		return
	case status >= http.StatusBadRequest && status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusTooManyRequests:
		// Port does not document a status for a duplicate identifier: one read tells a duplicate from a rejected body.
		if _, getErr := r.client.GetAISkill(ctx, identifier); getErr == nil {
			diags.AddError(summary, existsMessage+"\n\n"+err.Error())
			return
		}
	}
	aiSkillAddError(diags, summary, err, true)
}

func (r *aiSkillResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state aiSkillModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	identifier := state.Identifier.ValueString()
	entity, err := r.client.GetAISkill(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("AI skill not found",
			fmt.Sprintf("The AI skill %q no longer exists in Port and was removed from the Terraform state.", identifier))
		setAiSkillIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		aiSkillAddError(&resp.Diagnostics, fmt.Sprintf("Reading port_ai_skill (%s)", identifier), err, false)
		return
	}

	resp.Diagnostics.Append(flattenAiSkill(ctx, entity, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	setAiSkillIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *aiSkillResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state aiSkillModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := plan.Timeouts.Update(ctx, aiSkillDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, d := expandAiSkillPatch(ctx, &plan, &state)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(body) == 0 {
		// Only config-only values such as timeouts changed: nothing to send.
		next := aiSkillKeepPriorComputed(&plan, &state)
		setAiSkillIdentity(ctx, resp.Identity, &next, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		return
	}

	identifier := state.Identifier.ValueString()
	entity, err := r.client.PatchAISkill(ctx, identifier, body)
	if err != nil {
		aiSkillAddError(&resp.Diagnostics, fmt.Sprintf("Updating port_ai_skill (%s)", identifier), err, false)
		setAiSkillIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}

	next := plan
	resp.Diagnostics.Append(flattenAiSkill(ctx, entity, &next)...)
	if resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	setAiSkillIdentity(ctx, resp.Identity, &next, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *aiSkillResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state aiSkillModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := state.Timeouts.Delete(ctx, aiSkillDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	identifier := state.Identifier.ValueString()
	err := r.client.DeleteAISkill(ctx, identifier)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		aiSkillAddError(&resp.Diagnostics, fmt.Sprintf("Deleting port_ai_skill (%s)", identifier), err, false)
	}
}

func (r *aiSkillResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identifier := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity aiSkillIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	}

	if err := validateAiSkillIdentifier(identifier); err != nil {
		resp.Diagnostics.AddError("Invalid AI skill import ID",
			fmt.Sprintf("Expected an AI skill identifier matching %s, got %q: it %s.", aiSkillIdentifierPattern.String(), identifier, err))
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	if _, err := r.client.GetAISkill(ctx, identifier); err != nil {
		if errors.Is(err, portclient.ErrNotFound) {
			resp.Diagnostics.AddError("AI skill not found", fmt.Sprintf("The AI skill %q does not exist in Port.", identifier))
			return
		}
		aiSkillAddError(&resp.Diagnostics, fmt.Sprintf("Importing port_ai_skill (%s)", identifier), err, false)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	}
}
