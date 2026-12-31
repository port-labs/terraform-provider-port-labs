// SPDX-License-Identifier: MPL-2.0

package workflows

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ list.ListResource              = (*workflowListResource)(nil)
	_ list.ListResourceWithConfigure = (*workflowListResource)(nil)
)

func NewWorkflowListResource() list.ListResource {
	return &workflowListResource{}
}

type workflowListResource struct {
	client *portclient.Client
}

func (l *workflowListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workflow"
}

func (l *workflowListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = listschema.Schema{
		Description:         workflowListResourceDescription,
		MarkdownDescription: workflowListResourceDescription,
		Attributes:          map[string]listschema.Attribute{},
	}
}

func (l *workflowListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	l.client = framework.ResourceClient(req, resp)
}

func (l *workflowListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	if l.client == nil {
		diags := workflowDiagnostics("Port client not configured", "Configure the provider before listing workflows.")
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	summaries, err := l.client.ListWorkflows(ctx)
	if err != nil {
		stream.Results = list.ListResultsStreamDiagnostics(workflowDiagnostics("Listing port_workflow", err.Error()))
		return
	}

	stream.Results = func(push func(list.ListResult) bool) {
		var emitted int64
		for i := range summaries {
			if req.Limit > 0 && emitted >= req.Limit {
				return
			}
			result, ok := l.workflowListResult(ctx, req, &summaries[i])
			if !ok {
				continue
			}
			if !push(result) {
				return
			}
			emitted++
		}
	}
}

// workflowListResult builds one result; ok is false for a workflow deleted between the list and its read.
func (l *workflowListResource) workflowListResult(ctx context.Context, req list.ListRequest, s *portclient.WorkflowSummary) (list.ListResult, bool) {
	result := req.NewListResult(ctx)
	if s.Identifier == "" {
		result.Diagnostics.AddError("Listing port_workflow", "Port returned a workflow without an identifier.")
		return result, true
	}
	result.Diagnostics.Append(setWorkflowIdentity(ctx, result.Identity, s.Identifier)...)
	result.DisplayName = s.Identifier
	if s.Title != nil && *s.Title != "" {
		result.DisplayName = *s.Title
	}
	if !req.IncludeResource {
		return result, true
	}

	wf, err := l.client.GetWorkflow(ctx, s.Identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		return result, false
	}
	if err != nil {
		result.Diagnostics.AddError(fmt.Sprintf("Reading port_workflow %q", s.Identifier), err.Error())
		return result, true
	}
	state, err := workflowFlatten(wf, nil)
	if err != nil {
		result.Diagnostics.AddError(fmt.Sprintf("Reading port_workflow %q", s.Identifier), err.Error())
		return result, true
	}
	result.Diagnostics.Append(result.Resource.Set(ctx, &state)...)
	return result, true
}

func workflowDiagnostics(summary, detail string) diag.Diagnostics {
	var diags diag.Diagnostics
	diags.AddError(summary, detail)
	return diags
}
