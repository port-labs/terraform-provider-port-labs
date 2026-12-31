// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                = (*serviceAccountResource)(nil)
	_ resource.ResourceWithConfigure   = (*serviceAccountResource)(nil)
	_ resource.ResourceWithImportState = (*serviceAccountResource)(nil)
	_ resource.ResourceWithIdentity    = (*serviceAccountResource)(nil)
)

func init() {
	framework.RegisterResource("port_service_account", NewServiceAccountResource)
	framework.RegisterDataSource("port_service_account", NewServiceAccountDataSource)
}

// NewServiceAccountResource returns the port_service_account resource.
func NewServiceAccountResource() resource.Resource {
	return &serviceAccountResource{}
}

type serviceAccountResource struct {
	client *portclient.Client
}

const serviceAccountDefaultTimeout = 2 * time.Minute

// serviceAccountPrivateKey is the one private state key: a JSON array of the names of the organization
// secrets this resource wrote and has not confirmed deleted. It never holds a value.
const serviceAccountPrivateKey = "service_account_handoff_secrets"

func (r *serviceAccountResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_account"
}

func (r *serviceAccountResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = serviceAccountResourceSchema(ctx)
}

func (r *serviceAccountResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = serviceAccountIdentitySchema()
}

func (r *serviceAccountResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

// requireClient adds an error and returns false when the provider has no Port credentials.
func (r *serviceAccountResource) requireClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Port client not configured", "Configure the provider with Port credentials before managing service accounts.")
		return false
	}
	return true
}

// setServiceAccountIdentity sets the resource identity to the service account identifier. Terraform versions
// without identity support pass a nil identity.
func setServiceAccountIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, m *serviceAccountModel, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}
	diags.Append(identity.Set(ctx, &serviceAccountIdentityModel{Identifier: m.Identifier})...)
}

// serviceAccountImportHint is the command that adopts an existing service account.
func serviceAccountImportHint(identifier string) string {
	return fmt.Sprintf("terraform import port_service_account.<name> %s", identifier)
}

// serviceAccountPrivateNames reads the names of the secrets this resource wrote from private state.
func serviceAccountPrivateNames(ctx context.Context, private interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}, diags *diag.Diagnostics) []string {
	raw, d := private.GetKey(ctx, serviceAccountPrivateKey)
	diags.Append(d...)
	if len(raw) == 0 {
		return nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		diags.AddError("Invalid private state", "The saved list of hand-off secrets could not be read. Delete the organization secrets of this service account in Port by hand, then remove the resource from state.")
		return nil
	}
	return names
}

func (r *serviceAccountResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceAccountModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := plan.Timeouts.Create(ctx, serviceAccountDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body := expandServiceAccountCreate(ctx, &plan)
	identifier := plan.Identifier.ValueString()

	if serviceAccountKnown(plan.CredentialsSecretName) && plan.CredentialsSecretName.ValueString() != "" {
		r.createWithHandoff(ctx, &plan, body, resp)
		return
	}

	entity, clientID, err := r.client.CreateServiceAccountWithClientID(ctx, body)
	if err != nil {
		r.addCreateError(ctx, &resp.Diagnostics, identifier, err)
		return
	}

	state := plan
	flattenServiceAccount(entity, &state)
	state.ClientID = serviceAccountStringValue(clientID)
	setServiceAccountIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// createWithHandoff creates the account, writes its credentials to the two organization secrets and proves them
// with a token request, all inside one portclient call, so no credential reaches this package. See
// portclient.CreateServiceAccountWithHandoff for the order and the rollback.
func (r *serviceAccountResource) createWithHandoff(ctx context.Context, plan *serviceAccountModel, body map[string]any, resp *resource.CreateResponse) {
	identifier := plan.Identifier.ValueString()
	secretPath := path.Root("credentials_secret_name")
	entity, outcome, err := r.client.CreateServiceAccountWithHandoff(ctx, body, plan.CredentialsSecretName.ValueString())
	if err == nil {
		state := *plan
		flattenServiceAccount(entity, &state)
		state.ClientID = serviceAccountStringValue(outcome.ClientID)
		setServiceAccountIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		r.setPrivateNames(ctx, resp, outcome.Written)
		return
	}

	summary := fmt.Sprintf("Creating port_service_account (%s)", identifier)
	switch outcome.Step {
	case portclient.ServiceAccountHandoffStepCreate:
		r.addCreateError(ctx, &resp.Diagnostics, identifier, err)
		return
	case portclient.ServiceAccountHandoffStepPrecheck:
		if outcome.SecretExists {
			resp.Diagnostics.AddAttributeError(secretPath, summary, fmt.Sprintf(
				"Organization secret %q already exists. Choose another credentials_secret_name or delete the secret. Nothing was created.", outcome.FailedSecret))
			return
		}
		text := serviceAccountHandoffStatusText(outcome)
		if outcome.Status == http.StatusForbidden {
			text += ". The Port credential needs permission to read, create and delete organization secrets."
		}
		resp.Diagnostics.AddAttributeError(secretPath, summary, fmt.Sprintf(
			"Checking the organization secrets failed before anything was created: %s.", text))
		return
	}

	// The account was created and the hand-off failed (outcome.ClientID is the client ID, never a secret).
	rb := outcome.Rollback
	failed := serviceAccountHandoffStepText(outcome)
	if rb.AccountGone {
		text := fmt.Sprintf("Service account %q was created, but handing off its credentials failed at %s.", identifier, failed)
		if len(rb.DeletedSecrets) > 0 {
			text += fmt.Sprintf(" The service account was disabled and deleted, and the organization secrets %s were deleted; nothing was saved.", serviceAccountQuoteList(rb.DeletedSecrets))
		} else {
			text += " The service account was disabled and deleted; nothing was saved."
		}
		if len(rb.LeftoverSecrets) > 0 {
			text += fmt.Sprintf(" These organization secrets could not be deleted and hold credentials of the deleted account. Delete them in Port: %s.", serviceAccountQuoteList(rb.LeftoverSecrets))
		}
		text += " Fix the cause and apply again."
		resp.Diagnostics.AddAttributeError(secretPath, summary, text)
		return
	}

	// The rollback failed and the account still exists: save it so Terraform records it as tainted.
	if entity == nil {
		entity = &portclient.ServiceAccountEntity{Identifier: identifier, Properties: portclient.ServiceAccountProperties{PortType: portclient.ServiceAccountPortType}}
	}
	state := *plan
	flattenServiceAccount(entity, &state)
	state.ClientID = serviceAccountStringValue(outcome.ClientID)
	setServiceAccountIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	r.setPrivateNames(ctx, resp, rb.LeftoverSecrets)

	disabled := "It may still be active."
	if rb.AccountDisabled {
		disabled = "It is disabled."
	}
	steps := make([]string, 0, len(rb.Failures))
	for _, f := range rb.Failures {
		steps = append(steps, f.Step+" ("+serviceAccountStatusPhrase(f.Status, f.Code, f.TraceID)+")")
	}
	secrets := serviceAccountQuoteList(rb.LeftoverSecrets)
	if len(rb.LeftoverSecrets) == 0 {
		secrets = "(none left)"
	}
	resp.Diagnostics.AddError(summary, fmt.Sprintf(
		"Service account %q was created, but handing off its credentials failed at %s, and the cleanup failed (%s). The service account still exists. %s "+
			"Terraform saved it as tainted: run terraform apply to replace it or terraform destroy to remove it. "+
			"To clean up by hand, delete the service account %q and the organization secrets %s in Port.",
		identifier, failed, strings.Join(steps, "; "), disabled, identifier, secrets))
}

// setPrivateNames saves the names of the hand-off secrets that exist in private state. It writes names only.
func (r *serviceAccountResource) setPrivateNames(ctx context.Context, resp *resource.CreateResponse, names []string) {
	if names == nil {
		names = []string{}
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		resp.Diagnostics.AddError("Saving private state failed", "The list of hand-off secrets could not be encoded.")
		return
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, serviceAccountPrivateKey, encoded)...)
}

func serviceAccountQuoteList(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, n := range names {
		quoted = append(quoted, fmt.Sprintf("%q", n))
	}
	return strings.Join(quoted, ", ")
}

// serviceAccountStatusPhrase describes a failed request by status, code and trace id only.
func serviceAccountStatusPhrase(status int, code, trace string) string {
	parts := []string{}
	if status != 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", status))
	}
	if code != "" {
		parts = append(parts, code)
	}
	phrase := strings.Join(parts, " ")
	if trace != "" {
		if phrase != "" {
			phrase += ", "
		}
		phrase += "trace id " + trace
	}
	if phrase == "" {
		phrase = "no answer from Port"
	}
	return phrase
}

func serviceAccountHandoffStatusText(o *portclient.ServiceAccountHandoffOutcome) string {
	text := serviceAccountStatusPhrase(o.Status, o.Code, o.TraceID)
	if o.Reason != "" && o.Status == 0 {
		text = o.Reason
	}
	return text
}

// serviceAccountHandoffStepText names the failed step and its status, code and trace id.
func serviceAccountHandoffStepText(o *portclient.ServiceAccountHandoffOutcome) string {
	var step string
	switch o.Step {
	case portclient.ServiceAccountHandoffStepSecretWrite:
		step = fmt.Sprintf("writing the organization secret %q", o.FailedSecret)
	case portclient.ServiceAccountHandoffStepTokenCheck:
		step = "the access token check: the credentials could not obtain an access token"
	case portclient.ServiceAccountHandoffStepMissingCredentials:
		step = "reading the create response: it held no credentials"
	default:
		step = "reading the create response"
	}
	if o.Status == 0 && o.Reason == "" && o.Code == "" && o.TraceID == "" {
		return step
	}
	text := serviceAccountHandoffStatusText(o)
	if o.Status == http.StatusForbidden && o.Step == portclient.ServiceAccountHandoffStepSecretWrite {
		text += "; the Port credential needs permission to create organization secrets"
	}
	return fmt.Sprintf("%s (%s)", step, text)
}

// addCreateError explains a failed create. The create is sent once and never retried or adopted: an
// existing identifier (409, or another 4xx followed by one GET that finds it) gets an import hint, and an
// ambiguous failure says the service account may exist.
func (r *serviceAccountResource) addCreateError(ctx context.Context, diags *diag.Diagnostics, identifier string, err error) {
	summary := fmt.Sprintf("Creating port_service_account (%s)", identifier)
	existsMessage := fmt.Sprintf("Service account %q already exists in Port. Terraform did not change it. Import it with: %s",
		identifier, serviceAccountImportHint(identifier))

	if errors.Is(err, portclient.ErrConflict) {
		diags.AddError(summary, existsMessage+"\n\n"+err.Error())
		return
	}

	var apiErr *portclient.ServiceAccountError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, err.Error()+fmt.Sprintf("\n\nThe request did not complete, so the service account %q may have been created. Check it in Port and import it if it exists: %s",
			identifier, serviceAccountImportHint(identifier)))
		return
	}

	status := apiErr.Status
	switch {
	case status >= http.StatusInternalServerError:
		diags.AddError(summary, err.Error()+fmt.Sprintf("\n\nPort did not confirm the request, so the service account %q may have been created. Check it in Port and import it if it exists: %s",
			identifier, serviceAccountImportHint(identifier)))
		return
	case status >= http.StatusBadRequest && status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusTooManyRequests:
		// Port does not document a status for a duplicate identifier: one read tells a duplicate from a rejected body.
		if _, getErr := r.client.GetServiceAccount(ctx, identifier); getErr == nil {
			diags.AddError(summary, existsMessage+"\n\n"+err.Error())
			return
		}
	}
	serviceAccountAddError(diags, summary, err, true)
}

func (r *serviceAccountResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serviceAccountModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	identifier := state.Identifier.ValueString()
	entity, err := r.client.GetServiceAccount(ctx, identifier)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Service account not found",
			fmt.Sprintf("The service account %q no longer exists in Port and was removed from the Terraform state.", identifier))
		setServiceAccountIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		serviceAccountAddError(&resp.Diagnostics, fmt.Sprintf("Reading port_service_account (%s)", identifier), err, false)
		return
	}
	if err := checkServiceAccountType(entity); err != nil {
		// An error that keeps the state: Terraform stops before any delete, so a human user is never deleted.
		resp.Diagnostics.AddError(fmt.Sprintf("Reading port_service_account (%s)", identifier), err.Error())
		return
	}

	flattenServiceAccount(entity, &state)
	setServiceAccountIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *serviceAccountResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serviceAccountModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}

	timeout, d := plan.Timeouts.Update(ctx, serviceAccountDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body := expandServiceAccountPatch(ctx, &plan, &state)
	if len(body) == 0 {
		// Only config-only values such as timeouts changed: nothing to send.
		next := serviceAccountKeepPriorComputed(&plan, &state)
		setServiceAccountIdentity(ctx, resp.Identity, &next, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		return
	}

	identifier := state.Identifier.ValueString()
	entity, err := r.client.PatchServiceAccount(ctx, identifier, body)
	if err != nil {
		serviceAccountAddError(&resp.Diagnostics, fmt.Sprintf("Updating port_service_account (%s)", identifier), err, false)
		setServiceAccountIdentity(ctx, resp.Identity, &state, &resp.Diagnostics)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}

	next := plan
	flattenServiceAccount(entity, &next)
	// client_id never changes after creation and a PATCH response has no credentials: keep it from state.
	next.ClientID = state.ClientID
	setServiceAccountIdentity(ctx, resp.Identity, &next, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// Delete disables the service account, deletes the hand-off secrets this resource wrote, and then deletes the
// account. Disabling first makes the revocation of its credentials rest on documented behaviour.
func (r *serviceAccountResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serviceAccountModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	names := serviceAccountPrivateNames(ctx, req.Private, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, d := state.Timeouts.Delete(ctx, serviceAccountDefaultTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	identifier := state.Identifier.ValueString()
	summary := fmt.Sprintf("Deleting port_service_account (%s)", identifier)

	// (1) Disable: a disabled service account can no longer get tokens or use existing ones.
	accountGone := false
	if err := r.client.DisableServiceAccount(ctx, identifier); err != nil {
		if !errors.Is(err, portclient.ErrNotFound) {
			serviceAccountAddError(&resp.Diagnostics, summary, err, false)
			return
		}
		accountGone = true
	}

	// (2) Delete the hand-off secrets this resource wrote, and only those.
	for _, name := range names {
		if err := r.client.DeleteServiceAccountHandoffSecret(ctx, name); err != nil && !errors.Is(err, portclient.ErrNotFound) {
			resp.Diagnostics.AddError(summary, fmt.Sprintf(
				"Deleting the organization secret %q failed: %s. The service account %q is disabled but still exists, and so do the secrets that were not deleted yet. Run destroy again.",
				name, err.Error(), identifier))
			return
		}
	}

	// (3) Delete the account.
	if accountGone {
		return
	}
	if err := r.client.DeleteServiceAccount(ctx, identifier); err != nil && !errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddError(summary, fmt.Sprintf(
			"%s. The service account %q is now disabled but still exists in Port. Run destroy again.", err.Error(), identifier))
	}
}

func (r *serviceAccountResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identifier := req.ID
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		var identity serviceAccountIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identifier = identity.Identifier.ValueString()
	}

	if err := validateServiceAccountIdentifier(identifier); err != nil {
		resp.Diagnostics.AddError("Invalid service account import ID",
			fmt.Sprintf("Expected a service account identifier such as name@serviceaccounts.getport.io, got an ID that %s.", err))
		return
	}
	if !r.requireClient(&resp.Diagnostics) {
		return
	}
	entity, err := r.client.GetServiceAccount(ctx, identifier)
	if err != nil {
		if errors.Is(err, portclient.ErrNotFound) {
			resp.Diagnostics.AddError("Service account not found", fmt.Sprintf("The service account %q does not exist in Port.", identifier))
			return
		}
		serviceAccountAddError(&resp.Diagnostics, fmt.Sprintf("Importing port_service_account (%s)", identifier), err, false)
		return
	}
	if err := checkServiceAccountType(entity); err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Importing port_service_account (%s)", identifier), err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("identifier"), identifier)...)
	}
}
