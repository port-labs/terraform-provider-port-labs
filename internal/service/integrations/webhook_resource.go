// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.ResourceWithConfigure   = (*webhookResource)(nil)
	_ resource.ResourceWithIdentity    = (*webhookResource)(nil)
	_ resource.ResourceWithImportState = (*webhookResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*webhookResource)(nil)
)

type webhookResource struct{ client *portclient.Client }

func NewWebhookResource() resource.Resource { return &webhookResource{} }

func init() { framework.RegisterResource("port_webhook", NewWebhookResource) }

func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook"
}

func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = webhookResourceSchema()
}

func (r *webhookResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = webhookIdentitySchema()
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// webhookAddLockedSecurityError reports non-secret security changes that need a new secret_wo_version.
func webhookAddLockedSecurityError(diags *diag.Diagnostics, fields []string) {
	diags.AddAttributeError(path.Root("security").AtName("secret_wo_version"),
		"Changing security settings requires a new secret_wo_version",
		fmt.Sprintf("The provider sends the secret only when the webhook is created or when secret_wo_version changes, and Port may drop a stored secret when security is rewritten without it. security.%s changed while secret_wo_version stayed the same. Increase secret_wo_version and set secret_wo (the current secret or a new one) in the same change, or revert the setting.", strings.Join(fields, ", security.")))
}

// ModifyPlan fails a plan that changes a non-secret security setting while a secret is configured and its counter is
// unchanged (see webhookSecurityLockedFields).
func (r *webhookResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state types.Object
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("security"), &plan)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("security"), &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fields, diags := webhookSecurityLockedFields(ctx, plan, state)
	resp.Diagnostics.Append(diags...)
	if len(fields) > 0 {
		webhookAddLockedSecurityError(&resp.Diagnostics, fields)
	}
}

// webhookSetIdentity records the identifier as the identity of the resource.
func webhookSetIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, identifier types.String) diag.Diagnostics {
	if identity == nil {
		return nil
	}
	return identity.Set(ctx, &webhookIdentityModel{Identifier: identifier})
}

func webhookImportHint(identifier string) string {
	return fmt.Sprintf("terraform import port_webhook.<name> %s", identifier)
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing webhooks.")
		return
	}
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var configSecurity types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("security"), &configSecurity)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := webhookExpandCreate(ctx, plan, webhookConfigSecret(configSecurity))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	identifier := ""
	if webhookKnown(plan.Identifier) {
		identifier = plan.Identifier.ValueString()
		_, err := r.client.GetWebhook(ctx, identifier)
		switch {
		case err == nil:
			webhookAddExistsError(&resp.Diagnostics, identifier)
			return
		case !errors.Is(err, portclient.ErrNotFound):
			resp.Diagnostics.AddError(fmt.Sprintf("Checking port_webhook (%s)", identifier), err.Error())
			return
		}
	}

	answered, err := r.client.CreateWebhook(ctx, body)
	var ambiguous *portclient.WebhookAmbiguousCreateError
	switch {
	case err == nil:
	case errors.Is(err, portclient.ErrConflict):
		webhookAddExistsError(&resp.Diagnostics, identifier)
		return
	case errors.As(err, &ambiguous):
		resp.Diagnostics.AddError(webhookSummary("Creating", identifier),
			fmt.Sprintf("%s. Inspect the webhook on the Connectors page of Port; if it is the webhook you want, import it with: %s.", err, webhookImportHint(webhookIdentifierOrPlaceholder(identifier))))
		return
	default:
		webhookAddWriteError(&resp.Diagnostics, webhookSummary("Creating", identifier), err)
		return
	}
	if identifier == "" {
		identifier = answered
	}
	if identifier == "" {
		resp.Diagnostics.AddError("Creating port_webhook",
			"Port accepted the request but returned no identifier, so the webhook may have been created. Find it on the Connectors page of Port and import it with: "+webhookImportHint("<identifier>")+".")
		return
	}

	hook, err := r.client.GetWebhook(ctx, identifier)
	if err != nil {
		resp.Diagnostics.AddError(webhookSummary("Reading the created", identifier),
			fmt.Sprintf("Port created the webhook %q but reading it back failed, so it is not in the Terraform state: %s. Import it with: %s.", identifier, err, webhookImportHint(identifier)))
		return
	}
	state, diags := webhookFlatten(ctx, hook, identifier, &plan, true)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(webhookSetIdentity(ctx, resp.Identity, state.Identifier)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before reading webhooks.")
		return
	}
	var prior webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := prior.Identifier.ValueString()
	hook, err := r.client.GetWebhook(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.Append(webhookSetIdentity(ctx, resp.Identity, prior.Identifier)...)
		resp.Diagnostics.AddWarning("Webhook not found", fmt.Sprintf("port_webhook %q no longer exists in Port and is removed from the Terraform state.", identifier))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(webhookSummary("Reading", identifier), err.Error())
		return
	}
	state, diags := webhookFlatten(ctx, hook, identifier, &prior, true)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(webhookSetIdentity(ctx, resp.Identity, state.Identifier)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before managing webhooks.")
		return
	}
	var plan, prior webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	var configSecurity types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("security"), &configSecurity)...)
	if resp.Diagnostics.HasError() {
		return
	}
	identifier := prior.Identifier.ValueString()
	fields, diags := webhookSecurityLockedFields(ctx, plan.Security, prior.Security)
	resp.Diagnostics.Append(diags...)
	if len(fields) > 0 {
		webhookAddLockedSecurityError(&resp.Diagnostics, fields)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := webhookExpandPatch(ctx, plan, prior, webhookConfigSecret(configSecurity))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(body) == 0 {
		merged := webhookKeepKnown(plan, prior)
		resp.Diagnostics.Append(webhookSetIdentity(ctx, resp.Identity, merged.Identifier)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &merged)...)
		return
	}
	if err := r.client.UpdateWebhook(ctx, identifier, body); err != nil {
		webhookAddWriteError(&resp.Diagnostics, webhookSummary("Updating", identifier), err)
		return
	}
	hook, err := r.client.GetWebhook(ctx, identifier)
	if err != nil {
		resp.Diagnostics.AddError(webhookSummary("Reading the updated", identifier),
			fmt.Sprintf("Port updated the webhook %q but reading it back failed, so the Terraform state was not updated: %s. Run terraform refresh to read it again.", identifier, err))
		return
	}
	state, diags := webhookFlatten(ctx, hook, identifier, &plan, true)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(webhookSetIdentity(ctx, resp.Identity, state.Identifier)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// webhookKeepKnown returns the plan with every attribute Port computes and the plan left unknown taken from state, for
// an update that has nothing to send.
func webhookKeepKnown(plan, state webhookModel) webhookModel {
	if plan.Identifier.IsUnknown() {
		plan.Identifier = state.Identifier
	}
	if plan.Enabled.IsUnknown() {
		plan.Enabled = state.Enabled
	}
	if plan.IntegrationType.IsUnknown() {
		plan.IntegrationType = state.IntegrationType
	}
	if plan.WebhookKey.IsUnknown() {
		plan.WebhookKey = state.WebhookKey
	}
	if plan.URL.IsUnknown() {
		plan.URL = state.URL
	}
	if plan.CreatedAt.IsUnknown() {
		plan.CreatedAt = state.CreatedAt
	}
	if plan.CreatedBy.IsUnknown() {
		plan.CreatedBy = state.CreatedBy
	}
	if plan.UpdatedAt.IsUnknown() {
		plan.UpdatedAt = state.UpdatedAt
	}
	if plan.UpdatedBy.IsUnknown() {
		plan.UpdatedBy = state.UpdatedBy
	}
	return plan
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Port client not configured", "Configure the provider before deleting webhooks.")
		return
	}
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteWebhook(ctx, state.Identifier.ValueString()); err != nil {
		resp.Diagnostics.AddError(webhookSummary("Deleting", state.Identifier.ValueString()), err.Error())
	}
}

func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identifier := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity webhookIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	}
	if strings.TrimSpace(identifier) == "" {
		resp.Diagnostics.AddError("Invalid import ID", "The import ID is the identifier of the webhook, for example \"example-webhook\".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	resp.Diagnostics.Append(webhookSetIdentity(ctx, resp.Identity, types.StringValue(identifier))...)
}

func webhookSummary(action, identifier string) string {
	return fmt.Sprintf("%s port_webhook (%s)", action, webhookIdentifierOrPlaceholder(identifier))
}

func webhookIdentifierOrPlaceholder(identifier string) string {
	if identifier == "" {
		return "new"
	}
	return identifier
}

func webhookAddExistsError(diags *diag.Diagnostics, identifier string) {
	diags.AddAttributeError(path.Root("identifier"), "Webhook already exists",
		fmt.Sprintf("port_webhook %q already exists in Port, so it is not adopted. Import it with: %s.", identifier, webhookImportHint(identifier)))
}

var webhookErrorField = regexp.MustCompile(`(?:body)?/([A-Za-z]+)`)

var webhookWritableAttributes = map[string]string{
	"identifier": "identifier", "title": "title", "description": "description", "icon": "icon", "enabled": "enabled",
	"mappings": "mappings", "security": "security", "integrationType": "integration_type",
}

// webhookAddWriteError reports a failed create or update. A 400, 413 or 422 whose message names a top-level field of the
// webhook is an error on that attribute; every other failure is a general error. The message carries Port's text and
// trace id, never a request body.
func webhookAddWriteError(diags *diag.Diagnostics, summary string, err error) {
	var apiErr *portclient.WebhookAPIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 413 || apiErr.StatusCode == 422) {
		if match := webhookErrorField.FindStringSubmatch(apiErr.Message); match != nil {
			if attribute, ok := webhookWritableAttributes[match[1]]; ok {
				diags.AddAttributeError(path.Root(attribute), summary, err.Error())
				return
			}
		}
	}
	diags.AddError(summary, err.Error())
}
