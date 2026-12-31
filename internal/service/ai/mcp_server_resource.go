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
	_ resource.Resource                = (*mcpServerResource)(nil)
	_ resource.ResourceWithConfigure   = (*mcpServerResource)(nil)
	_ resource.ResourceWithImportState = (*mcpServerResource)(nil)
	_ resource.ResourceWithIdentity    = (*mcpServerResource)(nil)
)

func init() {
	framework.RegisterResource("port_mcp_server", NewMcpServerResource)
	framework.RegisterDataSource("port_mcp_server", NewMcpServerDataSource)
}

// NewMcpServerResource returns the port_mcp_server resource.
func NewMcpServerResource() resource.Resource {
	return &mcpServerResource{}
}

type mcpServerResource struct {
	client *portclient.Client
}

const mcpServerDefaultTimeout = 2 * time.Minute

func (r *mcpServerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mcp_server"
}

func (r *mcpServerResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = mcpServerResourceSchema(ctx)
}

func (r *mcpServerResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = mcpServerIdentitySchema()
}

func (r *mcpServerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// requireClient adds an error and returns false when the provider has no Port credentials.
func (r *mcpServerResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with Port credentials before managing MCP servers.")
		return false
	}
	return true
}

// setMcpServerIdentity sets the resource identity to the MCP server identifier. Terraform versions without
// identity support pass a nil identity.
func setMcpServerIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, m *mcpServerModel, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}
	diags.Append(identity.Set(ctx, &mcpServerIdentityModel{Identifier: m.Identifier})...)
}

// mcpServerImportHint is the command that adopts an existing MCP server.
func mcpServerImportHint(identifier string) string {
	return fmt.Sprintf("terraform import port_mcp_server.<name> %s", identifier)
}

func (r *mcpServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan mcpServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := plan.Timeouts.Create(ctx, mcpServerDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, d := expandMcpServerCreate(ctx, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := plan.Identifier.ValueString()
	entity, err := r.client.CreateMCPServer(ctx, body)
	if err != nil {
		r.addCreateError(ctx, &resp.Diagnostics, identifier, err, mcpServerSecretValues(ctx, &plan))
		return
	}

	state := plan
	resp.Diagnostics.Append(flattenMcpServer(ctx, entity, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	setMcpServerIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// addCreateError explains a failed create. The create is sent once and never retried or adopted: an
// existing identifier (409, or another 4xx followed by one GET that finds it) gets an import hint, and an
// ambiguous failure says the MCP server may exist.
func (r *mcpServerResource) addCreateError(ctx context.Context, diags *diag.Diagnostics, identifier string, err error, secrets []string) {
	summary := fmt.Sprintf("Creating port_mcp_server (%s)", identifier)
	existsMessage := fmt.Sprintf("An MCP server with the identifier %q already exists in Port. Terraform did not change it. Import it instead: %s",
		identifier, mcpServerImportHint(identifier))
	apiMessage := mcpServerRedact(err.Error(), secrets)

	if errors.Is(err, portclient.ErrConflict) {
		diags.AddError(summary, existsMessage+"\n\n"+apiMessage)
		return
	}

	var apiErr *portclient.MCPServerAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, apiMessage+fmt.Sprintf("\n\nThe request did not complete, so the MCP server %q may have been created. Check it in Port and import it if it exists: %s",
			identifier, mcpServerImportHint(identifier)))
		return
	}

	status := apiErr.StatusCode
	switch {
	case status >= http.StatusInternalServerError:
		diags.AddError(summary, apiMessage+fmt.Sprintf("\n\nPort did not confirm the request, so the MCP server %q may have been created. Check it in Port and import it if it exists: %s",
			identifier, mcpServerImportHint(identifier)))
		return
	case status >= http.StatusBadRequest && status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusTooManyRequests:
		// Port does not document a status for a duplicate identifier: one read tells a duplicate from a rejected body.
		if _, getErr := r.client.GetMCPServer(ctx, identifier); getErr == nil {
			diags.AddError(summary, existsMessage+"\n\n"+apiMessage)
			return
		}
	}
	mcpServerAddError(diags, summary, err, secrets)
}

func (r *mcpServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state mcpServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	identifier := state.Identifier.ValueString()
	entity, err := r.client.GetMCPServer(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("MCP server not found",
			fmt.Sprintf("The MCP server %q no longer exists in Port and was removed from the Terraform state.", identifier))
		setMcpServerIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		mcpServerAddError(&resp.Diagnostics, fmt.Sprintf("Reading port_mcp_server (%s)", identifier), err, mcpServerSecretValues(ctx, &state))
		return
	}

	resp.Diagnostics.Append(flattenMcpServer(ctx, entity, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	setMcpServerIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *mcpServerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state mcpServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := plan.Timeouts.Update(ctx, mcpServerDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, d := expandMcpServerPatch(ctx, &plan, &state)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(body) == 0 {
		// Only config-only values such as timeouts changed: nothing to send.
		next := mcpServerKeepPriorComputed(&plan, &state)
		setMcpServerIdentity(ctx, resp.Identity, &next, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		return
	}

	identifier := state.Identifier.ValueString()
	secrets := append(mcpServerSecretValues(ctx, &plan), mcpServerSecretValues(ctx, &state)...)
	entity, err := r.client.PatchMCPServer(ctx, identifier, body)
	if err != nil {
		mcpServerAddError(&resp.Diagnostics, fmt.Sprintf("Updating port_mcp_server (%s)", identifier), err, secrets)
		setMcpServerIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}

	next := plan
	resp.Diagnostics.Append(flattenMcpServer(ctx, entity, &next)...)
	if resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	setMcpServerIdentity(ctx, resp.Identity, &next, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *mcpServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state mcpServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := state.Timeouts.Delete(ctx, mcpServerDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	identifier := state.Identifier.ValueString()
	err := r.client.DeleteMCPServer(ctx, identifier)
	if err != nil && !errors.Is(err, portclient.ErrNotFound) {
		mcpServerAddError(&resp.Diagnostics, fmt.Sprintf("Deleting port_mcp_server (%s)", identifier), err, mcpServerSecretValues(ctx, &state))
	}
}

func (r *mcpServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identifier := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity mcpServerIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	}

	if err := validateMcpServerIdentifier(identifier); err != nil {
		resp.Diagnostics.AddError("Invalid MCP server import ID",
			fmt.Sprintf("Expected an MCP server identifier matching %s, got %q: it %s.", mcpServerIdentifierPattern.String(), identifier, err))
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	if _, err := r.client.GetMCPServer(ctx, identifier); err != nil {
		if errors.Is(err, portclient.ErrNotFound) {
			resp.Diagnostics.AddError("MCP server not found", fmt.Sprintf("The MCP server %q does not exist in Port.", identifier))
			return
		}
		mcpServerAddError(&resp.Diagnostics, fmt.Sprintf("Importing port_mcp_server (%s)", identifier), err, nil)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	}
}
