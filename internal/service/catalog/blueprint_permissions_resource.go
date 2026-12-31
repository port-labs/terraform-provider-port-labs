// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/provider/validate"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ resource.Resource                = (*blueprintPermissionsResource)(nil)
	_ resource.ResourceWithConfigure   = (*blueprintPermissionsResource)(nil)
	_ resource.ResourceWithImportState = (*blueprintPermissionsResource)(nil)
	_ resource.ResourceWithIdentity    = (*blueprintPermissionsResource)(nil)
)

func NewBlueprintPermissionsResource() resource.Resource {
	return &blueprintPermissionsResource{}
}

type blueprintPermissionsResource struct {
	client *portclient.Client
}

func (r *blueprintPermissionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blueprint_permissions"
}

func (r *blueprintPermissionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = blueprintPermissionsResourceSchema()
}

func (r *blueprintPermissionsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"blueprint_identifier": identityschema.StringAttribute{
				Description:       "Identifier of the blueprint whose permissions are managed.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *blueprintPermissionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, err := blueprintPermissionsClientFromProviderData(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Unexpected provider data", err.Error())
		return
	}
	r.client = client
}

func blueprintPermissionsClientFromProviderData(providerData any) (*portclient.Client, error) {
	switch typed := providerData.(type) {
	case *providermeta.Meta:
		return typed.PortClient, nil
	case *portclient.Client:
		return typed, nil
	default:
		return nil, fmt.Errorf("expected *providermeta.Meta or *portclient.Client, got %T. This is a bug in the provider", providerData)
	}
}

func (r *blueprintPermissionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != "" {
		if err := validate.ValidateBlueprintPermissionsImportID(req.ID); err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
	}
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("blueprint_identifier"), path.Root("blueprint_identifier"), req, resp)
}

func (r *blueprintPermissionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan blueprintPermissionsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	readConfigured := blueprintPermissionsReadConfigured(ctx, req.Config, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var store blueprintPermissionsPrivateStore
	if resp.Private != nil {
		store = resp.Private
	}
	state, ok := r.write(ctx, "Creating", &plan, nil, blueprintPermissionsOwnedKeys{}, readConfigured, &resp.Diagnostics, &resp.State, resp.Identity, store)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *blueprintPermissionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan blueprintPermissionsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	readConfigured := blueprintPermissionsReadConfigured(ctx, req.Config, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var prior blueprintPermissionsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var readStore, writeStore blueprintPermissionsPrivateStore
	if req.Private != nil {
		readStore = req.Private
	}
	if resp.Private != nil {
		writeStore = resp.Private
	}
	owned, ownedDiags := loadBlueprintPermissionsOwnedKeys(ctx, readStore)
	resp.Diagnostics.Append(ownedDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state, ok := r.write(ctx, "Updating", &plan, prior.Entities, owned, readConfigured, &resp.Diagnostics, &resp.State, resp.Identity, writeStore)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// write sends one PATCH of the managed children, reads the object back and flattens the response.
// After the PATCH it records the map keys the plan declares as owned in private state.
// It returns the state to store. When the PATCH succeeded but the read-back failed, it stores the plan (with
// the unknown read replaced by null) and the identity first, so the object stays tracked (§7).
func (r *blueprintPermissionsResource) write(
	ctx context.Context,
	operation string,
	plan *blueprintPermissionsModel,
	prior *blueprintPermissionsEntitiesModel,
	ownedBefore blueprintPermissionsOwnedKeys,
	readConfigured bool,
	diags *diag.Diagnostics,
	state interface {
		Set(ctx context.Context, val interface{}) diag.Diagnostics
	},
	identity interface {
		Set(ctx context.Context, val interface{}) diag.Diagnostics
	},
	private blueprintPermissionsPrivateStore,
) (*blueprintPermissionsModel, bool) {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider before managing blueprint permissions.")
		return nil, false
	}
	id := plan.BlueprintIdentifier.ValueString()
	subject := fmt.Sprintf("%s port_blueprint_permissions (%s)", operation, id)

	body, expandDiags := expandBlueprintPermissions(ctx, plan.Entities, prior, ownedBefore, readConfigured)
	diags.Append(expandDiags...)
	if diags.HasError() {
		return nil, false
	}
	if err := r.client.PatchBlueprintPermissions(ctx, id, body); err != nil {
		addBlueprintPermissionsAPIError(diags, subject, err)
		return nil, false
	}
	diags.Append(identity.Set(ctx, blueprintPermissionsIdentityModel{BlueprintIdentifier: types.StringValue(id)})...)
	diags.Append(saveBlueprintPermissionsOwnedKeys(ctx, private, blueprintPermissionsOwnedKeysOf(plan.Entities))...)

	document, err := r.client.GetBlueprintPermissionsAfterWrite(ctx, id)
	if err != nil {
		if plan.Entities != nil && blueprintPermissionsReadHasUnknown(plan.Entities.Read) {
			plan.Entities.Read = types.ObjectNull(blueprintPermissionsReadAttrTypes())
		}
		diags.Append(state.Set(ctx, plan)...)
		addBlueprintPermissionsAPIError(diags, "Reading "+subject+" after the write", err)
		return nil, false
	}
	flattened, flattenDiags := flattenBlueprintPermissions(ctx, id, document, plan.Entities)
	diags.Append(flattenDiags...)
	if diags.HasError() {
		return nil, false
	}
	return &flattened, true
}

func blueprintPermissionsReadHasUnknown(read types.Object) bool {
	if read.IsUnknown() {
		return true
	}
	for _, value := range read.Attributes() {
		if value.IsUnknown() {
			return true
		}
	}
	return false
}

// blueprintPermissionsReadConfigured reports whether the configuration sets `entities.read`. An unconfigured
// `read` keeps Port's value in the plan, so the plan alone cannot say whether the resource owns the key.
// Without a configuration (unit tests calling Create or Update directly) it falls back to the plan value.
func blueprintPermissionsReadConfigured(ctx context.Context, config tfsdk.Config, plan *blueprintPermissionsModel, diags *diag.Diagnostics) bool {
	if config.Raw.Type() == nil {
		return plan.Entities != nil && !plan.Entities.Read.IsNull() && !plan.Entities.Read.IsUnknown()
	}
	var read types.Object
	diags.Append(config.GetAttribute(ctx, path.Root("entities").AtName("read"), &read)...)
	return !read.IsNull() && !read.IsUnknown()
}

func (r *blueprintPermissionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing blueprint permissions.")
		return
	}
	var state blueprintPermissionsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.BlueprintIdentifier.ValueString()
	identity := blueprintPermissionsIdentityModel{BlueprintIdentifier: state.BlueprintIdentifier}

	document, err := r.client.GetBlueprintPermissions(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning(
			"Blueprint permissions not found",
			fmt.Sprintf("port_blueprint_permissions %q no longer exists (its blueprint was not found) and has been removed from state.", id),
		)
		resp.Diagnostics.Append(resp.Identity.Set(ctx, identity)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addBlueprintPermissionsAPIError(&resp.Diagnostics, fmt.Sprintf("Reading port_blueprint_permissions (%s)", id), err)
		return
	}

	flattened, flattenDiags := flattenBlueprintPermissions(ctx, id, document, state.Entities)
	resp.Diagnostics.Append(flattenDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &flattened)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, identity)...)
}

// Delete makes no API call: Port has neither a delete endpoint nor a null that resets permissions to defaults, so
// the permissions stay in Port. The warning says so; the framework removes the state.
func (r *blueprintPermissionsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state blueprintPermissionsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	id := state.BlueprintIdentifier.ValueString()
	resp.Diagnostics.AddWarning(
		"Blueprint permissions stay in Port",
		fmt.Sprintf("Port cannot delete or reset the permissions of blueprint %q. They remain as last applied; "+
			"only the Terraform state is removed.", id),
	)
}

// addBlueprintPermissionsAPIError maps a rejected configured value (400, 404, 422) to an attribute error and
// everything else (401, 403, 429, 5xx, transport) to a plain error.
func addBlueprintPermissionsAPIError(diags *diag.Diagnostics, summary string, err error) {
	var apiErr *portclient.BlueprintPermissionsError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusNotFound:
			diags.AddAttributeError(path.Root("blueprint_identifier"), summary,
				"Port reports that the blueprint does not exist: "+err.Error())
			return
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			diags.AddAttributeError(path.Root("entities"), summary,
				"Port rejected the permissions (for example an unknown user, role, team, property key or policy rule): "+err.Error())
			return
		}
	}
	diags.AddError(summary, err.Error())
}
