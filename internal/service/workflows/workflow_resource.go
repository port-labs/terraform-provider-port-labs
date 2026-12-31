// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                   = (*workflowResource)(nil)
	_ resource.ResourceWithConfigure      = (*workflowResource)(nil)
	_ resource.ResourceWithImportState    = (*workflowResource)(nil)
	_ resource.ResourceWithIdentity       = (*workflowResource)(nil)
	_ resource.ResourceWithValidateConfig = (*workflowResource)(nil)
)

func init() {
	framework.RegisterResource("port_workflow", NewWorkflowResource)
	framework.RegisterDataSource("port_workflow", NewWorkflowDataSource)
	framework.RegisterListResource("port_workflow", NewWorkflowListResource)
}

func NewWorkflowResource() resource.Resource {
	return &workflowResource{}
}

type workflowResource struct {
	client *portclient.Client
}

func (r *workflowResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workflow"
}

func (r *workflowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = workflowResourceSchema()
}

func (r *workflowResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = workflowIdentitySchema()
}

func (r *workflowResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// ValidateConfig runs the graph rules (V1-V8, V23) that need the whole node and connection lists; it needs no client.
func (r *workflowResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var nodes, connections types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("node"), &nodes)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("connections"), &connections)...)
	if resp.Diagnostics.HasError() || nodes.IsUnknown() || connections.IsUnknown() {
		return
	}
	nodeTree, _ := workflowValueToTree(nodes).([]any)
	connTree, _ := workflowValueToTree(connections).([]any)
	for _, issue := range append(workflowValidateTrigger(nodeTree), workflowValidateGraph(nodeTree, connTree)...) {
		resp.Diagnostics.AddAttributeError(issue.path, issue.summary, issue.detail)
	}
}

func (r *workflowResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider before managing workflows.")
		return false
	}
	return true
}

func setWorkflowIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, identifier string) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, workflowIdentityModel{Identifier: types.StringValue(identifier)})
}

func (r *workflowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan workflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.Identifier.ValueString()

	body, err := workflowExpand(&plan, false)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Building the request for port_workflow %q", id), err.Error())
		return
	}
	wf, err := r.client.CreateWorkflow(ctx, body)
	if err != nil {
		workflowCreateDiagnostics(&resp.Diagnostics, id, err)
		return
	}
	state, err := workflowFlatten(wf, &plan)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading the created port_workflow %q", id), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)

	// Port can answer a GET with 404 for a moment after it acknowledged the POST. The refresh that follows an apply
	// would then drop the workflow from the state and leave it in Port, so wait until it is readable. The state is
	// already saved: a workflow that stays unreadable is reported, never lost.
	if _, err := r.client.WaitWorkflowReadable(ctx, id); err != nil {
		resp.Diagnostics.AddWarning(fmt.Sprintf("port_workflow %q is not readable yet", id),
			fmt.Sprintf("Port created the workflow but did not return it from a read within %s: %s. The next refresh can report it as missing; if it does, import it with: terraform import port_workflow.<name> %s", portclient.WorkflowConsistencyTimeout, err.Error(), id))
	}
}

func (r *workflowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var prior workflowResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := prior.Identifier.ValueString()

	wf, err := r.client.GetWorkflow(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Workflow not found",
			fmt.Sprintf("port_workflow %q no longer exists in Port and was removed from the state.", id))
		resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_workflow %q", id), err.Error())
		return
	}
	state, err := workflowFlatten(wf, &prior)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_workflow %q", id), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)
}

func (r *workflowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var plan, prior workflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := prior.Identifier.ValueString()

	planBody, err := workflowExpand(&plan, true)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Building the request for port_workflow %q", id), err.Error())
		return
	}
	priorBody, err := workflowExpand(&prior, true)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Building the comparison for port_workflow %q", id), err.Error())
		return
	}

	// Every PUT creates a workflow version, so a plan whose body equals the state body sends nothing.
	// allow_anyone_to_view_runs is unknown in the plan when it is not configured: compare it as the state value
	// and leave it out of the PUT body, so Port keeps what it has.
	compare := planBody
	if _, sent := planBody["allowAnyoneToViewRuns"]; !sent {
		compare = make(map[string]any, len(planBody)+1)
		for k, v := range planBody {
			compare[k] = v
		}
		if v, ok := priorBody["allowAnyoneToViewRuns"]; ok {
			compare["allowAnyoneToViewRuns"] = v
		}
	}
	if workflowBodiesEqual(compare, priorBody) {
		next := plan
		if next.AllowAnyoneToViewRuns.IsUnknown() {
			next.AllowAnyoneToViewRuns = prior.AllowAnyoneToViewRuns
		}
		next.WorkflowVersionIdentifier = prior.WorkflowVersionIdentifier
		next.UpdatedAt = prior.UpdatedAt
		next.UpdatedBy = prior.UpdatedBy
		next.CreatedAt = prior.CreatedAt
		next.CreatedBy = prior.CreatedBy
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)
		return
	}

	wf, err := r.client.UpdateWorkflow(ctx, id, planBody)
	if err != nil {
		workflowAddAPIError(&resp.Diagnostics, fmt.Sprintf("Updating port_workflow %q", id), err)
		return
	}
	// Port stamps every new workflow version with its own createdAt and createdBy, and the PUT answer carries other
	// values than the read that follows (seen in TestAccPortWorkflow_update), so created_* are unknown in an
	// update plan and the state is flattened from a read of the version the PUT created, which is what a refresh and
	// an import return. A read that never shows that version (read-after-write lag) or fails is an error: the state
	// is the prior state, never the plan or the PUT answer, and the PUT is not repeated.
	putVersion := ""
	if wf.WorkflowVersionIdentifier != nil {
		putVersion = *wf.WorkflowVersionIdentifier
	}
	read, err := r.client.WaitWorkflowVersion(ctx, id, putVersion)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("port_workflow %q was updated but could not be read back", id),
			fmt.Sprintf("Port accepted the update and created workflow version %q, but reading that version back failed: %s\n\nThe state still holds the workflow as it was before the update; the next refresh reads the workflow from Port, and the next plan shows what is left to apply. The update is not repeated.", putVersion, err.Error()))
		resp.Diagnostics.Append(resp.State.Set(ctx, &prior)...)
		resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)
		return
	}
	next, err := workflowFlatten(read, &plan)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Reading the updated port_workflow %q", id), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)
}

func (r *workflowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	var state workflowResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.Identifier.ValueString()
	if err := r.client.DeleteWorkflow(ctx, id); err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Deleting port_workflow %q", id), err.Error())
		return
	}
	// Port can still return the workflow for a moment after it acknowledged the DELETE: wait until it is gone, so a
	// read right after the destroy does not find it.
	if err := r.client.WaitWorkflowGone(ctx, id); err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Deleting port_workflow %q", id), err.Error())
	}
}

// ImportState accepts the workflow identifier as the import ID, or a resource identity (Terraform 1.12+).
// The identity wins when both are given.
func (r *workflowResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var id string
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity workflowIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		id = identity.Identifier.ValueString()
	} else {
		id = req.ID
	}
	if err := workflowCheckImportID(id); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), id)...)
	resp.Diagnostics.Append(setWorkflowIdentity(ctx, resp.Identity, id)...)
}

func workflowCheckImportID(id string) error {
	if id == "" || len([]rune(id)) > 60 || !workflowIdentifierPattern.MatchString(id) {
		return fmt.Errorf("the import ID must be the workflow identifier: 1 to 60 characters, letters, digits, @, _, : and -. Got %q", id)
	}
	return nil
}

// ---- diagnostics

func workflowCreateDiagnostics(diags *diag.Diagnostics, id string, err error) {
	summary := fmt.Sprintf("Creating port_workflow %q", id)
	if errors.Is(err, portclient.ErrConflict) {
		diags.AddAttributeError(path.Root("identifier"), summary,
			fmt.Sprintf("port_workflow %q already exists — import it with: terraform import port_workflow.<name> %s", id, id))
		return
	}
	var apiErr *portclient.WorkflowError
	if errors.As(err, &apiErr) && apiErr.Status < 500 {
		workflowAddAPIError(diags, summary, err)
		return
	}
	diags.AddError(summary, fmt.Sprintf("%s\n\nThe request is not repeated, so the workflow may have been created. Check Port, and if it exists import it with: terraform import port_workflow.<name> %s", err.Error(), id))
}

var workflowErrorIndexPattern = regexp.MustCompile(`\b(nodes|connections)(?:\[(\d+)\]|[/.](\d+))`)

// workflowErrorPath is the attribute a Port validation message names ("nodes[2]", "nodes/2", "connections[0]"), if any.
func workflowErrorPath(message string) (path.Path, bool) {
	m := workflowErrorIndexPattern.FindStringSubmatch(message)
	if m == nil {
		return path.Empty(), false
	}
	index := m[2]
	if index == "" {
		index = m[3]
	}
	i, err := strconv.Atoi(index)
	if err != nil {
		return path.Empty(), false
	}
	if m[1] == "nodes" {
		return path.Root("node").AtListIndex(i), true
	}
	return path.Root("connections").AtListIndex(i), true
}

// workflowAddAPIError reports an API error. A message that names a node or a connection becomes an attribute error at
// that block; any other keeps Port's message and trace id as a plain error.
func workflowAddAPIError(diags *diag.Diagnostics, summary string, err error) {
	if p, ok := workflowErrorPath(err.Error()); ok {
		diags.AddAttributeError(p, summary, err.Error())
		return
	}
	diags.AddError(summary, err.Error())
}
