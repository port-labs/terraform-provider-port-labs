// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*organizationSecretResource)(nil)
	_ resource.ResourceWithConfigure   = (*organizationSecretResource)(nil)
	_ resource.ResourceWithImportState = (*organizationSecretResource)(nil)
	_ resource.ResourceWithIdentity    = (*organizationSecretResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*organizationSecretResource)(nil)
)

const (
	organizationSecretReadAfterWriteAttempts = 5
	organizationSecretReadAfterWriteBudget   = 10 * time.Second
)

// organizationSecretReadAfterWriteDelay is the pause between read-back attempts after a write; tests shorten it.
var organizationSecretReadAfterWriteDelay = 500 * time.Millisecond

func NewOrganizationSecretResource() resource.Resource {
	return &organizationSecretResource{}
}

func init() {
	framework.RegisterResource("port_organization_secret", NewOrganizationSecretResource)
}

type organizationSecretResource struct {
	client *portclient.Client
}

func (r *organizationSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_secret"
}

func (r *organizationSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = organizationSecretResourceSchema()
}

func (r *organizationSecretResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = organizationSecretIdentitySchema()
}

func (r *organizationSecretResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *organizationSecretResource) clientMissing(diags *diag.Diagnostics) bool {
	if r.client != nil {
		return false
	}
	diags.AddError("Port client not configured", "Configure the provider with Port credentials before managing port_organization_secret.")
	return true
}

func setOrganizationSecretIdentity(ctx context.Context, identity interface {
	Set(context.Context, any) diag.Diagnostics
}, name string, diags *diag.Diagnostics) {
	diags.Append(identity.Set(ctx, organizationSecretIdentityModel{SecretName: types.StringValue(name)})...)
}

// ModifyPlan rejects a create without a value and warns when a counter change would send nothing.
func (r *organizationSecretResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config organizationSecretResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		if config.SecretValueWO.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("secret_value_wo"), "Missing organization secret value",
				fmt.Sprintf("secret_value_wo is required when creating port_organization_secret %q: Port needs a value to create the secret.", config.SecretName.ValueString()))
		}
		return
	}

	var plan, state organizationSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.SecretValueWO.IsNull() && !plan.SecretValueWOVersion.IsUnknown() && organizationSecretValueDue(plan, state) {
		resp.Diagnostics.AddAttributeWarning(path.Root("secret_value_wo"), "Organization secret value not set",
			"secret_value_wo_version changed but secret_value_wo is not configured, so nothing is sent to Port and the stored value is left unchanged.")
	}
}

// getOrganizationSecretAfterWrite reads a secret back after a successful write, retrying only a not-found answer
// for a bounded time.
func getOrganizationSecretAfterWrite(ctx context.Context, c *portclient.Client, name string) (*portclient.OrganizationSecret, error) {
	deadline := time.Now().Add(organizationSecretReadAfterWriteBudget)
	for attempt := 1; ; attempt++ {
		api, err := c.GetOrganizationSecret(ctx, name)
		if err == nil {
			return api, nil
		}
		if !errors.Is(err, portclient.ErrNotFound) || attempt >= organizationSecretReadAfterWriteAttempts || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(organizationSecretReadAfterWriteDelay):
		}
	}
}

func (r *organizationSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.clientMissing(&resp.Diagnostics) {
		return
	}
	var plan, config organizationSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := plan.SecretName.ValueString()
	if config.SecretValueWO.IsNull() || config.SecretValueWO.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("secret_value_wo"), "Missing organization secret value",
			fmt.Sprintf("secret_value_wo is required when creating port_organization_secret %q.", name))
		return
	}
	value := config.SecretValueWO.ValueString()

	if err := r.client.CreateOrganizationSecret(ctx, expandOrganizationSecretCreate(plan, config)); err != nil {
		r.createFailed(ctx, name, value, err, &resp.Diagnostics)
		return
	}

	api, err := getOrganizationSecretAfterWrite(ctx, r.client, name)
	if resp.Identity != nil {
		setOrganizationSecretIdentity(ctx, resp.Identity, name, &resp.Diagnostics)
	}
	if err != nil {
		// The secret was created but cannot be read back: keep it tracked (tainted) instead of leaking it.
		tracked := plan
		tracked.CreatedAt = timetypes.NewRFC3339Null()
		tracked.UpdatedAt = timetypes.NewRFC3339Null()
		resp.Diagnostics.Append(resp.State.Set(ctx, &tracked)...)
		addOrganizationSecretError(&resp.Diagnostics, "read", name, fmt.Errorf("the secret was created but could not be read back: %w", err), value)
		return
	}

	read, diags := flattenOrganizationSecret(api, name)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := plan
	applyOrganizationSecretRead(&state, read)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// createFailed explains a failed POST. A POST is never replayed: a refused request (4xx) means the object, if found,
// pre-existed; after a 5xx or a transport error the outcome is unknown, so at most one GET looks for the object.
func (r *organizationSecretResource) createFailed(ctx context.Context, name, value string, err error, diags *diag.Diagnostics) {
	var apiErr *portclient.OrganizationSecretAPIError
	isAPI := errors.As(err, &apiErr)
	refused := isAPI && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 &&
		apiErr.StatusCode != 401 && apiErr.StatusCode != 403 && apiErr.StatusCode != 413 && apiErr.StatusCode != 429
	ambiguous := !isAPI || apiErr.StatusCode >= 500

	if refused || ambiguous {
		if _, getErr := r.client.GetOrganizationSecret(ctx, name); getErr == nil {
			if refused {
				diags.AddError("Organization secret already exists",
					fmt.Sprintf("An organization secret named %q already exists, so Port refused to create it (%s). To manage it with Terraform, import it: terraform import port_organization_secret.<name> %s",
						name, redactOrganizationSecretValue(err.Error(), value), name))
			} else {
				diags.AddError("Organization secret may exist",
					fmt.Sprintf("Creating the organization secret %q failed (%s), but a secret with that name exists. It may have been created by this request or by someone else. Inspect it in Port and, if it is yours, import it: terraform import port_organization_secret.<name> %s. Nothing was overwritten or deleted.",
						name, redactOrganizationSecretValue(err.Error(), value), name))
			}
			return
		}
	}
	addOrganizationSecretError(diags, "create", name, err, value)
}

func (r *organizationSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.clientMissing(&resp.Diagnostics) {
		return
	}
	var state organizationSecretResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.SecretName.ValueString()
	if resp.Identity != nil {
		setOrganizationSecretIdentity(ctx, resp.Identity, name, &resp.Diagnostics)
	}

	api, err := r.client.GetOrganizationSecret(ctx, name)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Organization secret not found",
			fmt.Sprintf("port_organization_secret %q no longer exists in Port and was removed from the Terraform state. The next plan recreates it.", name))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addOrganizationSecretError(&resp.Diagnostics, "read", name, err, "")
		return
	}
	read, diags := flattenOrganizationSecret(api, name)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	applyOrganizationSecretRead(&state, read)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *organizationSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.clientMissing(&resp.Diagnostics) {
		return
	}
	var plan, state, config organizationSecretResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.SecretName.ValueString()
	if resp.Identity != nil {
		setOrganizationSecretIdentity(ctx, resp.Identity, name, &resp.Diagnostics)
	}

	patch := expandOrganizationSecretPatch(plan, state, config)
	if !patch.IsEmpty() {
		if err := r.client.UpdateOrganizationSecret(ctx, name, patch); err != nil {
			addOrganizationSecretError(&resp.Diagnostics, "update", name, err, config.SecretValueWO.ValueString())
			return
		}
	}

	api, err := r.client.GetOrganizationSecret(ctx, name)
	if err != nil {
		addOrganizationSecretError(&resp.Diagnostics, "read", name, err, config.SecretValueWO.ValueString())
		return
	}
	read, diags := flattenOrganizationSecret(api, name)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	next := plan
	applyOrganizationSecretRead(&next, read)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *organizationSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.clientMissing(&resp.Diagnostics) {
		return
	}
	var state organizationSecretResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.SecretName.ValueString()
	if err := r.client.DeleteOrganizationSecret(ctx, name); err != nil {
		addOrganizationSecretError(&resp.Diagnostics, "delete", name, err, "")
	}
}

// ImportState accepts the secret name as the import ID or, for an import block with identity, from the identity.
// The name is validated exactly as received: it is never trimmed.
func (r *organizationSecretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name := req.ID
	if name == "" && req.Identity != nil {
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("secret_name"), &name)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if !validOrganizationSecretName(name) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("expected <secret_name> (1-100 characters: letters, digits, - and _), got %q", name))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("secret_name"), name)...)
	if resp.Identity != nil {
		setOrganizationSecretIdentity(ctx, resp.Identity, name, &resp.Diagnostics)
	}
}
