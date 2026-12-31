// SPDX-License-Identifier: MPL-2.0

package pages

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

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*pagePermissionsResource)(nil)
	_ resource.ResourceWithConfigure   = (*pagePermissionsResource)(nil)
	_ resource.ResourceWithImportState = (*pagePermissionsResource)(nil)
	_ resource.ResourceWithIdentity    = (*pagePermissionsResource)(nil)
)

// A page's permissions are created by Port together with the page, so a request right after the page was
// created can still answer 404. Create and Update retry a 404 for this long; Read and the data source never do.
// The values are variables so that tests can shorten them.
var (
	pagePermissionsPropagationTimeout = 2 * time.Minute
	pagePermissionsPropagationDelay   = 2 * time.Second
	pagePermissionsPropagationMaxWait = 10 * time.Second
)

type pagePermissionsIdentity struct {
	PageIdentifier types.String `tfsdk:"page_identifier"`
}

type pagePermissionsResource struct {
	client *portclient.Client
}

// NewPagePermissionsResource returns the port_page_permissions resource.
func NewPagePermissionsResource() resource.Resource { return &pagePermissionsResource{} }

func init() { framework.RegisterResource("port_page_permissions", NewPagePermissionsResource) }

func (r *pagePermissionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_page_permissions"
}

func (r *pagePermissionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = pagePermissionsResourceSchema()
}

func (r *pagePermissionsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = pagePermissionsIdentitySchema()
}

func (r *pagePermissionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *pagePermissionsResource) notConfigured(diags *diag.Diagnostics) bool {
	if r.client != nil {
		return false
	}
	diags.AddError("Port client not configured", "Configure the provider before managing page permissions.")
	return true
}

// pagePermissionsAttempt is one request of the propagation retry.
type pagePermissionsAttempt func() (*portclient.PagePermissions, error)

// pagePermissionsPrincipalNotFoundError is a PATCH that answered 404 although the page's permissions exist:
// Port cannot resolve a user, role or team in the lists sent. It never matches portclient.ErrNotFound,
// so it is never reported as a missing page.
type pagePermissionsPrincipalNotFoundError struct {
	err *portclient.PagePermissionsAPIError
}

func (e *pagePermissionsPrincipalNotFoundError) Error() string { return e.err.Error() }

// pagePermissionsWait sleeps for delay or until ctx ends, and returns the next, capped delay.
func pagePermissionsWait(ctx context.Context, delay time.Duration) (time.Duration, error) {
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return delay, ctx.Err()
	case <-timer.C:
	}
	delay *= 2
	if delay > pagePermissionsPropagationMaxWait {
		delay = pagePermissionsPropagationMaxWait
	}
	return delay, nil
}

// pagePermissionsRetryNotFound repeats attempt while Port answers 404, until the propagation timeout or ctx ends.
func pagePermissionsRetryNotFound(ctx context.Context, attempt pagePermissionsAttempt) (*portclient.PagePermissions, error) {
	deadline := time.Now().Add(pagePermissionsPropagationTimeout)
	delay := pagePermissionsPropagationDelay
	for {
		permissions, err := attempt()
		if err == nil || !errors.Is(err, portclient.ErrNotFound) {
			return permissions, err
		}
		if !time.Now().Add(delay).Before(deadline) {
			return nil, err
		}
		var waitErr error
		if delay, waitErr = pagePermissionsWait(ctx, delay); waitErr != nil {
			return nil, waitErr
		}
	}
}

// pagePermissionsPatchWithConfirmation sends the patch. A 404 is told apart by one confirming GET of the
// permissions: while that GET answers 404 the page is not visible yet and the patch is retried until the
// propagation timeout; once it answers 200 the page exists, the patch is sent one more time, and a second 404
// names a principal Port cannot resolve, which is reported at once.
func (r *pagePermissionsResource) patchWithConfirmation(ctx context.Context, id string, patch portclient.PagePermissionsPatch) (*portclient.PagePermissions, error) {
	deadline := time.Now().Add(pagePermissionsPropagationTimeout)
	delay := pagePermissionsPropagationDelay
	for {
		permissions, err := r.client.PatchPagePermissions(ctx, id, patch)
		if err == nil || !errors.Is(err, portclient.ErrNotFound) {
			return permissions, err
		}
		_, getErr := r.client.GetPagePermissions(ctx, id)
		switch {
		case getErr == nil || errors.Is(getErr, portclient.ErrPagePermissionsResponse):
			permissions, err = r.client.PatchPagePermissions(ctx, id, patch)
			if err != nil && errors.Is(err, portclient.ErrNotFound) {
				var apiErr *portclient.PagePermissionsAPIError
				if !errors.As(err, &apiErr) {
					apiErr = &portclient.PagePermissionsAPIError{StatusCode: http.StatusNotFound, Message: err.Error()}
				}
				return nil, &pagePermissionsPrincipalNotFoundError{err: apiErr}
			}
			return permissions, err
		case errors.Is(getErr, portclient.ErrNotFound):
			if !time.Now().Add(delay).Before(deadline) {
				return nil, err
			}
			var waitErr error
			if delay, waitErr = pagePermissionsWait(ctx, delay); waitErr != nil {
				return nil, waitErr
			}
		default:
			return nil, getErr
		}
	}
}

// write sends the patch, or reads the permissions when there is nothing to send. A 404 is retried while the
// page's permissions are not visible. A successful answer that cannot be used is replaced by one
// follow-up read.
func (r *pagePermissionsResource) write(ctx context.Context, id string, patch portclient.PagePermissionsPatch) (*portclient.PagePermissions, error) {
	var permissions *portclient.PagePermissions
	var err error
	if patch.Empty() {
		permissions, err = pagePermissionsRetryNotFound(ctx, func() (*portclient.PagePermissions, error) {
			return r.client.GetPagePermissions(ctx, id)
		})
	} else {
		permissions, err = r.patchWithConfirmation(ctx, id, patch)
	}
	if err != nil && errors.Is(err, portclient.ErrPagePermissionsResponse) {
		return r.client.GetPagePermissions(ctx, id)
	}
	return permissions, err
}

// pagePermissionsAddAPIError turns an API error into a diagnostic. selection is nil for a read.
func pagePermissionsAddAPIError(diags *diag.Diagnostics, action, id string, selection pagePermissionsSelection, err error) {
	var principal *pagePermissionsPrincipalNotFoundError
	if errors.As(err, &principal) {
		detail := fmt.Sprintf("Port could not find a user, role or team in the page permissions sent for page %q: %s", id, principal.err.Message)
		if principal.err.Message == "" {
			detail = fmt.Sprintf("Port could not find a user, role or team in the page permissions sent for page %q: HTTP 404", id)
		}
		if principal.err.TraceID != "" {
			detail += fmt.Sprintf(" (trace id %s)", principal.err.TraceID)
		}
		detail += ". Users are matched by email address, roles by name and teams by team identifier (the identifier of the team's _team entity, which can differ from the team name)."
		pagePermissionsAddInvalid(diags, detail, selection)
		return
	}
	if errors.Is(err, portclient.ErrNotFound) {
		diags.AddAttributeError(path.Root("page_identifier"), "Page not found",
			fmt.Sprintf("Port has no page %q, or the page is not visible to this provider's credentials: %s", id, err))
		return
	}
	var apiErr *portclient.PagePermissionsAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			if len(selection) == 0 {
				break
			}
			pagePermissionsAddInvalid(diags, fmt.Sprintf("Port rejected the page permissions of page %q: %s", id, apiErr), selection)
			return
		case http.StatusForbidden:
			diags.AddError(action, fmt.Sprintf("Port refused the request for page %q: %s. Writing page permissions needs the Port Admin role.", id, apiErr))
			return
		}
	}
	diags.AddError(action, fmt.Sprintf("Page %q: %s", id, err))
}

// pagePermissionsAddInvalid reports "Invalid page permissions" on the one list sent, else on the scope when
// every list sent is in one scope, else as a general error listing the paths sent.
func pagePermissionsAddInvalid(diags *diag.Diagnostics, detail string, selection pagePermissionsSelection) {
	if attrPath, ok := pagePermissionsWriteErrorPath(selection); ok {
		diags.AddAttributeError(attrPath, "Invalid page permissions", detail)
		return
	}
	if len(selection) == 0 {
		diags.AddError("Invalid page permissions", detail)
		return
	}
	diags.AddError("Invalid page permissions", detail+" Lists sent: "+strings.Join(pagePermissionsSentPaths(selection), ", ")+".")
}

func (r *pagePermissionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan pagePermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.PageIdentifier.ValueString()
	selection, diags := pagePermissionsSelect(ctx, plan, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	permissions, err := r.write(ctx, id, pagePermissionsPatch(selection))
	if err != nil {
		pagePermissionsAddAPIError(&resp.Diagnostics, "Creating page permissions", id, selection, err)
		return
	}
	stored := flattenPagePermissions(permissions)
	state := pagePermissionsStateAfterWrite(plan, selection, stored)
	state.ID = plan.PageIdentifier
	resp.Diagnostics.Append(pagePermissionsWriteRecord(ctx, resp.Private, pagePermissionsRecordFromModel(plan))...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pagePermissionsIdentity{PageIdentifier: plan.PageIdentifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(pagePermissionsMismatches(selection, stored)...)
}

func (r *pagePermissionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var state pagePermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	record, diags := pagePermissionsReadRecord(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.PageIdentifier.ValueString()
	// Keep the identity before a possible removal of the state.
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pagePermissionsIdentity{PageIdentifier: state.PageIdentifier})...)
	permissions, err := r.client.GetPagePermissions(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Page not found",
			fmt.Sprintf("The permissions of page %q no longer exist in Port. The resource is removed from state.", id))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading page permissions", fmt.Sprintf("Page %q: %s", id, err))
		return
	}
	state.ID = state.PageIdentifier
	state.Read, state.Update = pagePermissionsProject(flattenPagePermissions(permissions), record)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *pagePermissionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan, prior pagePermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	priorRecord, diags := pagePermissionsReadRecord(ctx, req.Private)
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
			resp.Diagnostics.Append(pagePermissionsWriteRecord(ctx, resp.Private, *priorRecord)...)
		}
	}()
	if resp.Diagnostics.HasError() {
		return
	}

	id := plan.PageIdentifier.ValueString()
	selection, diags := pagePermissionsSelect(ctx, plan, &prior)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	patch := pagePermissionsPatch(selection)
	state := plan
	state.ID = prior.ID
	var stored pagePermissionsValues
	if !patch.Empty() {
		permissions, err := r.write(ctx, id, patch)
		if err != nil {
			pagePermissionsAddAPIError(&resp.Diagnostics, "Updating page permissions", id, selection, err)
			return
		}
		written = true
		stored = flattenPagePermissions(permissions)
		state = pagePermissionsStateAfterWrite(plan, selection, stored)
		state.ID = prior.ID
	}
	resp.Diagnostics.Append(pagePermissionsWriteRecord(ctx, resp.Private, pagePermissionsRecordFromModel(plan))...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pagePermissionsIdentity{PageIdentifier: plan.PageIdentifier})...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(pagePermissionsMismatches(selection, stored)...)
}

// Delete sends nothing: the API can neither delete nor reset page permissions, so the last applied
// lists stay in Port and the user is told.
func (r *pagePermissionsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state pagePermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	detail := fmt.Sprintf("The permissions of page %q stay in Port as they were last applied: the Port API cannot delete or reset page permissions.", state.PageIdentifier.ValueString())
	if lists := pagePermissionsStateLists(state); len(lists) > 0 {
		detail += " Lists managed by this resource: " + strings.Join(lists, ", ") + "."
	}
	resp.Diagnostics.AddWarning("Page permissions remain in Port", detail)
}

func (r *pagePermissionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identifier types.String
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("page_identifier"), &identifier)...)
		if resp.Diagnostics.HasError() {
			return
		}
	} else {
		identifier = types.StringValue(req.ID)
	}
	if identifier.IsNull() || identifier.IsUnknown() || !validPagePermissionsIdentifier(identifier.ValueString()) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected a page identifier such as `example-page` or `$home`, got %q.", identifier.ValueString()))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("page_identifier"), identifier)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identifier)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &pagePermissionsIdentity{PageIdentifier: identifier})...)
}
