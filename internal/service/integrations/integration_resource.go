// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"errors"
	"fmt"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

var (
	_ resource.Resource                     = (*integrationResource)(nil)
	_ resource.ResourceWithConfigure        = (*integrationResource)(nil)
	_ resource.ResourceWithImportState      = (*integrationResource)(nil)
	_ resource.ResourceWithIdentity         = (*integrationResource)(nil)
	_ resource.ResourceWithModifyPlan       = (*integrationResource)(nil)
	_ resource.ResourceWithConfigValidators = (*integrationResource)(nil)
)

type integrationResource struct {
	client *portclient.Client
}

// NewIntegrationResource returns the port_integration resource.
func NewIntegrationResource() resource.Resource { return &integrationResource{} }

func init() { framework.RegisterResource("port_integration", NewIntegrationResource) }

func (r *integrationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_integration"
}

func (r *integrationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = integrationResourceSchema()
}

func (r *integrationResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = integrationIdentitySchema()
}

func (r *integrationResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{integrationHostedIDValidator{}}
}

func (r *integrationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = framework.ResourceClient(req, resp)
}

func (r *integrationResource) notConfigured(diags *diag.Diagnostics) bool {
	if r.client != nil {
		return false
	}
	diags.AddError("Port client not configured", "Configure the provider before managing integrations: the provider is not configured.")
	return true
}

func integrationIdentityOf(id types.String) *integrationIdentityModel {
	return &integrationIdentityModel{InstallationID: id}
}

// ---- errors

var integrationAPIFields = map[string]string{
	"installationId":            "installation_id",
	"installationAppType":       "installation_app_type",
	"installationType":          "installation_type",
	"title":                     "title",
	"version":                   "version",
	"pinnedVersion":             "pinned_version",
	"spec":                      "spec",
	"config":                    "config",
	"changelogDestination":      "changelog_destination",
	"createPortResourcesOrigin": "create_port_resources_origin",
}

// integrationAttributeFor finds the attribute a 400, 404 or 422 is about: the sent attribute whose API field name is in
// Port's details.path or message, else the only attribute sent. ok is false when it cannot be told.
func integrationAttributeFor(apiErr *portclient.IntegrationAPIError, sent []string) (string, bool) {
	isSent := map[string]bool{}
	for _, name := range sent {
		isSent[name] = true
	}
	var matches []string
	for field, attribute := range integrationAPIFields {
		if !isSent[attribute] {
			continue
		}
		pathHead := strings.SplitN(strings.TrimPrefix(apiErr.DetailsPath, "/"), "/", 2)[0]
		if pathHead == field || strings.Contains(apiErr.Message, field) {
			matches = append(matches, attribute)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	if len(matches) == 0 && len(sent) == 1 {
		return sent[0], true
	}
	return "", false
}

// integrationAddWriteError maps an error of a POST or PATCH to a diagnostic. Diagnostics never include a
// request body, a spec value or a token.
func integrationAddWriteError(diags *diag.Diagnostics, action, id string, err error, sent []string, creating bool) {
	var apiErr *portclient.IntegrationAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(action, fmt.Sprintf("Integration %q: %s", id, err))
		return
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		if !creating && apiErr.StatusCode == http.StatusNotFound {
			diags.AddError("Integration not found", fmt.Sprintf("Port has no integration %q any more: %s", id, apiErr))
			return
		}
		if attribute, ok := integrationAttributeFor(apiErr, sent); ok {
			diags.AddAttributeError(path.Root(attribute), "Port rejected the integration", fmt.Sprintf("Integration %q: %s", id, apiErr))
			return
		}
		diags.AddError("Port rejected the integration", fmt.Sprintf("Integration %q: %s. Attributes sent: %s.", id, apiErr, strings.Join(sent, ", ")))
	case http.StatusForbidden:
		diags.AddError(action, fmt.Sprintf("Integration %q: %s. Updating an integration needs the Port admin role (the update:integrations scope), and creating one the create:integrations scope.", id, apiErr))
	default:
		diags.AddError(action, fmt.Sprintf("Integration %q: %s", id, apiErr))
	}
}

func integrationExistsMessage(apiErr *portclient.IntegrationAPIError) bool {
	message := strings.ToLower(apiErr.Message)
	return strings.Contains(message, "already exist") || strings.Contains(message, "already in use") || strings.Contains(message, "already been")
}

func integrationImportHint(id string) string {
	return fmt.Sprintf("To manage it with Terraform, add an import block (import { to = port_integration.example, id = %q }) or run: terraform import port_integration.example %s", id, id)
}

// integrationCreateFailed reports a failed POST. After an answer that does not say whether Port created
// the integration, one GET by key tells whether it exists: that proves existence, not ownership, so it is never adopted.
func (r *integrationResource) integrationCreateFailed(ctx context.Context, diags *diag.Diagnostics, id string, err error, sent []string) {
	var apiErr *portclient.IntegrationAPIError
	known := errors.As(err, &apiErr)
	if known && (apiErr.StatusCode == http.StatusConflict ||
		((apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusUnprocessableEntity) && integrationExistsMessage(apiErr))) {
		diags.AddAttributeError(path.Root("installation_id"), "Integration already exists",
			fmt.Sprintf("Port already has an integration %q: %s. %s", id, apiErr, integrationImportHint(id)))
		return
	}
	if !known || apiErr.StatusCode >= http.StatusInternalServerError {
		if _, getErr := r.client.GetIntegration(ctx, id); getErr == nil {
			diags.AddError("Integration may have been created",
				fmt.Sprintf("Creating integration %q failed with %q, and an integration with this installation_id exists in Port. It may have been created by this request or by another writer, so Terraform did not adopt it and keeps no state. Inspect it in Port. %s", id, err, integrationImportHint(id)))
			return
		}
	}
	integrationAddWriteError(diags, "Creating integration", id, err, sent, true)
}

func integrationSentAttributes(cfg integrationResourceModel) []string {
	sent := []string{"installation_id", "installation_app_type"}
	for name, set := range map[string]bool{
		"installation_type":            !cfg.InstallationType.IsNull() && !cfg.InstallationType.IsUnknown(),
		"create_port_resources_origin": !cfg.CreatePortResourcesOrigin.IsNull() && !cfg.CreatePortResourcesOrigin.IsUnknown(),
		"title":                        !cfg.Title.IsNull() && !cfg.Title.IsUnknown(),
		"version":                      !cfg.Version.IsNull() && !cfg.Version.IsUnknown(),
		"pinned_version":               !cfg.PinnedVersion.IsNull() && !cfg.PinnedVersion.IsUnknown(),
		"spec":                         !cfg.Spec.IsNull() && !cfg.Spec.IsUnknown(),
		"config":                       !cfg.Config.IsNull() && !cfg.Config.IsUnknown(),
		"changelog_destination":        !cfg.ChangelogDestination.IsNull() && !cfg.ChangelogDestination.IsUnknown(),
	} {
		if set {
			sent = append(sent, name)
		}
	}
	return sent
}

// integrationWaitDiagnostic reports a wait that ended without the expected state.
func integrationWaitDiagnostic(diags *diag.Diagnostics, action, id string, err error) {
	var waitErr *integrationWaitError
	if errors.As(err, &waitErr) && waitErr.Timeout {
		diags.AddError(action, fmt.Sprintf("%s. Check the integration in Port, then apply again.", err))
		return
	}
	diags.AddError(action, fmt.Sprintf("Integration %q: %s", id, err))
}

// integrationReportMismatches adds one attribute error per value Port stored differently from the configuration.
func integrationReportMismatches(diags *diag.Diagnostics, mismatches []integrationMismatch) {
	for _, m := range mismatches {
		diags.AddAttributeError(path.Root(m.Attribute), "Port stored a different value", m.Detail+". Terraform keeps the value Port stored.")
	}
}

// ---- plan

// integrationReplaces reports whether the plan replaces the integration, and whether create_port_resources_origin
// is the reason.
func integrationReplaces(plan, state integrationResourceModel, record *integrationOwnership) (replace, originReason bool) {
	if !plan.InstallationID.IsUnknown() && !plan.InstallationID.Equal(state.InstallationID) {
		replace = true
	}
	if !state.InstallationAppType.IsNull() && !plan.InstallationAppType.IsUnknown() && !plan.InstallationAppType.Equal(state.InstallationAppType) {
		replace = true
	}
	if !state.InstallationType.IsNull() && !plan.InstallationType.IsUnknown() && !plan.InstallationType.Equal(state.InstallationType) {
		replace = true
	}
	if !plan.CreatePortResourcesOrigin.IsNull() && !plan.CreatePortResourcesOrigin.IsUnknown() {
		switch {
		case !state.CreatePortResourcesOrigin.IsNull() && !plan.CreatePortResourcesOrigin.Equal(state.CreatePortResourcesOrigin):
			originReason = true
		case state.CreatePortResourcesOrigin.IsNull() && record != nil:
			originReason = true
		}
	}
	return replace || originReason, originReason
}

func (r *integrationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, cfg, state integrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	creating := req.State.Raw.IsNull()
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	record, diags := integrationReadRecord(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	replacing := false
	if !creating {
		var originReason bool
		replacing, originReason = integrationReplaces(plan, state, record)
		if originReason {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("create_port_resources_origin"))
		}
		if replacing && cfg.InstallationType.IsNull() {
			// The new integration takes Port's default type, not the type of the old one.
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("installation_type"), types.StringUnknown())...)
		}
	}

	if creating || replacing {
		r.planCreate(ctx, cfg, resp)
		return
	}

	for _, attribute := range integrationRemovals(record, cfg) {
		if attribute == "changelog_destination" {
			resp.Diagnostics.AddAttributeError(path.Root(attribute), "Removing a managed key is not supported",
				"Terraform owns changelog_destination, which the configuration no longer sets. Port documents no way to clear it, so nothing is sent. "+
					"Keep it configured with the value Port should keep, or stop managing it: remove the resource from state with terraform state rm and import it again without it.")
			continue
		}
		resp.Diagnostics.AddAttributeError(path.Root(attribute), "Removing a managed document is not supported",
			fmt.Sprintf("Terraform owns %s as a whole document, which the configuration no longer sets. Port replaces the document as a whole and documents no way to clear it, so nothing is sent. "+
				"Keep %s configured with the complete document Port should keep, or stop managing it: remove the resource from state with terraform state rm and import it again without %s, which leaves the document in Port untouched.",
				attribute, attribute, attribute))
	}
	for _, attribute := range integrationRemovedAttrs(record, cfg) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(attribute), types.StringUnknown())...)
	}
}

// planCreate holds the checks of a plan that creates the integration: config on create and spec validation.
func (r *integrationResource) planCreate(ctx context.Context, cfg integrationResourceModel, resp *resource.ModifyPlanResponse) {
	if !cfg.Config.IsNull() && !cfg.Config.IsUnknown() && !cfg.CreatePortResourcesOrigin.IsUnknown() {
		if cfg.CreatePortResourcesOrigin.IsNull() || cfg.CreatePortResourcesOrigin.ValueString() != "Empty" {
			resp.Diagnostics.AddAttributeError(path.Root("config"), "config needs create_port_resources_origin = \"Empty\"",
				"Port provisions default resources when it creates an integration and overwrites a config sent on create, unless create_port_resources_origin is \"Empty\". "+
					"Set create_port_resources_origin = \"Empty\" to create the integration with this config, or create it without config and add config in a second apply.")
		}
	}
	r.planValidateSpec(ctx, cfg, resp)
}

// planValidateSpec asks Port to validate the spec of a Port-hosted integration at plan time, on create only.
func (r *integrationResource) planValidateSpec(ctx context.Context, cfg integrationResourceModel, resp *resource.ModifyPlanResponse) {
	if r.client == nil || cfg.InstallationID.IsNull() || cfg.InstallationID.IsUnknown() || cfg.InstallationAppType.IsNull() || cfg.InstallationAppType.IsUnknown() ||
		cfg.InstallationType.IsNull() || cfg.InstallationType.IsUnknown() {
		return
	}
	spec, present, err := integrationDocOf(cfg.Spec)
	if err != nil || !present {
		return
	}
	var body map[string]any
	switch cfg.InstallationType.ValueString() {
	case "Saas":
		if _, ok := spec["integrationSpec"].(map[string]any); !ok {
			return
		}
		body = map[string]any{
			"installationId": cfg.InstallationID.ValueString(), "installationType": "Saas", "validationMode": "full", "spec": spec,
			"options": map[string]any{"skipSecretExistenceCheck": true},
		}
	case "SaasOAuth2":
		appSpec, ok := spec["appSpec"].(map[string]any)
		if !ok {
			return
		}
		body = map[string]any{
			"installationId": cfg.InstallationID.ValueString(), "installationType": "SaasOAuth2", "validationMode": "appSpec",
			"spec": map[string]any{"appSpec": appSpec},
		}
	default:
		return
	}
	outcome, err := r.client.ValidateIntegrationSpec(ctx, cfg.InstallationAppType.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(path.Root("spec"), "Could not validate the spec",
			fmt.Sprintf("Port could not validate the spec of integration %q at plan time: %s. The spec is sent when the integration is created.", cfg.InstallationID.ValueString(), err))
		return
	}
	if !outcome.Valid {
		detail := fmt.Sprintf("Port rejected the spec of integration %q: %s", cfg.InstallationID.ValueString(), outcome.Message)
		if outcome.TraceID != "" {
			detail += fmt.Sprintf(" (trace_id=%s)", outcome.TraceID)
		}
		resp.Diagnostics.AddAttributeError(path.Root("spec"), "Port rejected the integration spec", detail)
	}
}

// ---- create

func (r *integrationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan, cfg integrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := cfg.InstallationID.ValueString()
	body, diags := integrationCreateBody(ctx, cfg)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	spec, _, _ := integrationDocOf(cfg.Spec)
	config, _, _ := integrationDocOf(cfg.Config)
	record := integrationRecordFromConfig(cfg)

	status, err := r.client.CreateIntegration(ctx, body)
	if err != nil {
		r.integrationCreateFailed(ctx, &resp.Diagnostics, id, err, integrationSentAttributes(cfg))
		return
	}
	target := integrationWaitAppear
	if status == http.StatusAccepted {
		target = integrationWaitSettled
	}
	last, waitErr := waitIntegration(ctx, r.client, id, target, integrationCreateWaitTimeout)
	if last == nil {
		// Port accepted the POST, so the integration exists even though no GET result is available (a timeout or a
		// read error). Record what is known: the installation_id and the planned values, the identity and
		// the ownership record. Terraform tracks the resource as tainted and the next refresh reads the real object.
		if waitErr == nil {
			waitErr = errors.New("the integration was not returned by Port")
		}
		state := integrationStateFromPlan(plan, id)
		resp.Diagnostics.Append(integrationWriteRecord(ctx, resp.Private, record)...)
		resp.Diagnostics.Append(resp.Identity.Set(ctx, integrationIdentityOf(state.InstallationID))...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		var timeout *integrationWaitError
		if errors.As(waitErr, &timeout) && timeout.Timeout {
			resp.Diagnostics.AddError("Creating integration",
				fmt.Sprintf("Port accepted integration %q but it did not appear within %s. It is recorded in state as tainted. Check the integration in Port, then apply again.", id, integrationCreateWaitTimeout))
			return
		}
		resp.Diagnostics.AddError("Creating integration",
			fmt.Sprintf("Port accepted integration %q but reading it back failed: %s. It is recorded in state as tainted. Check the integration in Port, then apply again.", id, waitErr))
		return
	}
	state := flattenIntegration(last, plan, record, false)
	resp.Diagnostics.Append(integrationWriteRecord(ctx, resp.Private, record)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, integrationIdentityOf(state.InstallationID))...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if waitErr != nil {
		integrationWaitDiagnostic(&resp.Diagnostics, "Creating integration", id, waitErr)
		return
	}
	integrationReportMismatches(&resp.Diagnostics, integrationMismatches(ctx, cfg, state, spec, config))
}

// integrationStateFromPlan is the state of a create whose POST succeeded but whose readback gave no result: the
// installation_id and the planned values, with every unknown value null. Read replaces it at the next refresh.
func integrationStateFromPlan(plan integrationResourceModel, id string) integrationResourceModel {
	state := plan
	state.InstallationID = types.StringValue(id)
	for _, value := range []*types.String{&state.InstallationAppType, &state.InstallationType, &state.CreatePortResourcesOrigin,
		&state.Title, &state.Version, &state.PinnedVersion, &state.Status} {
		if value.IsUnknown() {
			*value = types.StringNull()
		}
	}
	if state.Spec.IsUnknown() {
		state.Spec = jsontypes.NewNormalizedNull()
	}
	if state.Config.IsUnknown() {
		state.Config = jsontypes.NewNormalizedNull()
	}
	if state.ChangelogDestination.IsUnknown() {
		state.ChangelogDestination = types.ObjectNull(integrationChangelogDestinationAttrTypes)
	}
	return state
}

// ---- read

func (r *integrationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var state integrationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	record, diags := integrationReadRecord(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.InstallationID.ValueString()
	// Keep the identity before a possible removal of the state.
	resp.Diagnostics.Append(resp.Identity.Set(ctx, integrationIdentityOf(state.InstallationID))...)
	integration, err := r.client.GetIntegration(ctx, id)
	if errors.Is(err, portclient.ErrNotFound) {
		resp.Diagnostics.AddWarning("Integration not found",
			fmt.Sprintf("Integration %q no longer exists in Port. The resource is removed from state.", id))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading integration", fmt.Sprintf("Integration %q: %s", id, err))
		return
	}
	next := flattenIntegration(integration, state, record, false)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// ---- update

func (r *integrationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var plan, prior, cfg integrationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	priorRecord, diags := integrationReadRecord(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	// An error before the PATCH leaves the prior state and the prior record: the response would otherwise start
	// from the plan. After a 2xx PATCH the state is the latest read (the planned values when no read is available)
	// and the record is the new one.
	committed := false
	defer func() {
		if !resp.Diagnostics.HasError() || committed {
			return
		}
		resp.State = req.State
		if priorRecord != nil {
			resp.Diagnostics.Append(integrationWriteRecord(ctx, resp.Private, priorRecord)...)
		}
	}()
	if resp.Diagnostics.HasError() {
		return
	}

	id := prior.InstallationID.ValueString()
	cfgSpec, _, _ := integrationDocOf(cfg.Spec)
	cfgConfig, _, _ := integrationDocOf(cfg.Config)
	priorSpec, _, _ := integrationDocOf(prior.Spec)
	priorConfig, _, _ := integrationDocOf(prior.Config)
	record := integrationRecordFromConfig(cfg)

	changelogDiffers := false
	if !cfg.ChangelogDestination.IsNull() && !cfg.ChangelogDestination.IsUnknown() {
		wanted, d := integrationChangelogModel(ctx, cfg.ChangelogDestination)
		resp.Diagnostics.Append(d...)
		current, d := integrationChangelogModel(ctx, prior.ChangelogDestination)
		resp.Diagnostics.Append(d...)
		changelogDiffers = integrationChangelogDiffers(wanted, current, prior.ChangelogDestination.IsNull())
	}
	body, d := integrationPatchBody(ctx, integrationPatchInput{
		Config: cfg, Plan: plan, Prior: prior, CfgSpec: cfgSpec, CfgConfig: cfgConfig, PriorSpec: priorSpec, PriorConfig: priorConfig,
		Record: priorRecord, ChangelogDiffersFromPrior: changelogDiffers,
	})
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	var waitErr error
	var latest *portclient.Integration
	patched := len(body) != 0
	if patched {
		status, err := r.client.PatchIntegration(ctx, id, body)
		if err != nil {
			integrationAddWriteError(&resp.Diagnostics, "Updating integration", id, err, integrationPatchedAttributes(body), false)
			return
		}
		committed = true
		if status == http.StatusAccepted {
			latest, waitErr = waitIntegration(ctx, r.client, id, integrationWaitSettled, integrationUpdateWaitTimeout)
		}
	}
	if latest == nil && waitErr == nil {
		var err error
		if latest, err = r.client.GetIntegration(ctx, id); err != nil {
			waitErr = err
		}
	}
	if latest == nil {
		if !patched {
			// Nothing was sent, so the prior state and the prior record stay (the deferred reset above).
			resp.Diagnostics.AddError("Reading updated integration", fmt.Sprintf("Integration %q: %s", id, waitErr))
			return
		}
		// Port accepted the PATCH but no readback is available: the sent keys are owned now, so the
		// record is the new one and the state is the planned values with every unknown value null. The next refresh
		// reads the real object.
		committed = true
		state := integrationStateFromPlan(plan, id)
		resp.Diagnostics.Append(integrationWriteRecord(ctx, resp.Private, record)...)
		resp.Diagnostics.Append(resp.Identity.Set(ctx, integrationIdentityOf(state.InstallationID))...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		var timeout *integrationWaitError
		if errors.As(waitErr, &timeout) && timeout.Timeout {
			resp.Diagnostics.AddError("Updating integration",
				fmt.Sprintf("Port accepted the update of integration %q but it did not settle within %s. The planned values are recorded in state. Check the integration in Port, then apply again.", id, integrationUpdateWaitTimeout))
			return
		}
		resp.Diagnostics.AddError("Updating integration",
			fmt.Sprintf("Port accepted the update of integration %q but reading it back failed: %s. The planned values are recorded in state. Check the integration in Port, then apply again.", id, waitErr))
		return
	}
	committed = true
	state := flattenIntegration(latest, plan, record, false)
	resp.Diagnostics.Append(integrationWriteRecord(ctx, resp.Private, record)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, integrationIdentityOf(state.InstallationID))...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if waitErr != nil {
		integrationWaitDiagnostic(&resp.Diagnostics, "Updating integration", id, waitErr)
		return
	}
	integrationReportMismatches(&resp.Diagnostics, integrationMismatches(ctx, cfg, state, cfgSpec, cfgConfig))
}

// integrationPatchedAttributes names the attributes a PATCH body carries.
func integrationPatchedAttributes(body map[string]any) []string {
	var out []string
	for field, attribute := range integrationAPIFields {
		if _, ok := body[field]; ok {
			out = append(out, attribute)
		}
	}
	return out
}

// ---- delete

func (r *integrationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	var state integrationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.InstallationID.ValueString()
	if _, err := r.client.DeleteIntegration(ctx, id); err != nil {
		if errors.Is(err, portclient.ErrNotFound) {
			return
		}
		integrationAddWriteError(&resp.Diagnostics, "Deleting integration", id, err, nil, false)
		return
	}
	if _, err := waitIntegration(ctx, r.client, id, integrationWaitGone, integrationDeleteWaitTimeout); err != nil {
		integrationWaitDiagnostic(&resp.Diagnostics, "Deleting integration", id, err)
	}
}

// ---- import

func (r *integrationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identifier types.String
	if req.Identity != nil && !req.Identity.Raw.IsNull() {
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("installation_id"), &identifier)...)
		if resp.Diagnostics.HasError() {
			return
		}
	} else {
		identifier = types.StringValue(req.ID)
	}
	id := identifier.ValueString()
	if identifier.IsNull() || identifier.IsUnknown() || id == "" || len(id) > 53 || !integrationInstallationIDPattern.MatchString(id) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("expected an installation ID such as example-integration (1 to 53 characters: lowercase letters, digits, hyphens and underscores), got %q.", id))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("installation_id"), identifier)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, integrationIdentityOf(identifier))...)
}
