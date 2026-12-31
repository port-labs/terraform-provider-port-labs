// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// flattenOrganizationSecret is the one flatten for Create, Read, Update, import and the data source. An empty or
// absent description and an empty or absent timestamp are known nulls, never unknown, "" or "null".
func flattenOrganizationSecret(api *portclient.OrganizationSecret, fallbackName string) (organizationSecretReadModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := organizationSecretReadModel{
		SecretName:  types.StringValue(api.SecretName),
		Description: types.StringNull(),
	}
	if api.SecretName == "" {
		out.SecretName = types.StringValue(fallbackName)
	}
	if api.Description != nil && *api.Description != "" {
		out.Description = types.StringValue(*api.Description)
	}
	out.CreatedAt = organizationSecretTimestamp("created_at", api.CreatedAt, &diags)
	out.UpdatedAt = organizationSecretTimestamp("updated_at", api.UpdatedAt, &diags)
	return out, diags
}

func organizationSecretTimestamp(attribute string, raw *string, diags *diag.Diagnostics) timetypes.RFC3339 {
	if raw == nil || *raw == "" {
		return timetypes.NewRFC3339Null()
	}
	value, d := timetypes.NewRFC3339Value(*raw)
	if d.HasError() {
		diags.AddAttributeError(path.Root(attribute), "Invalid organization secret timestamp",
			fmt.Sprintf("Port returned %q for %s, which is not an RFC 3339 time.", *raw, attribute))
		return timetypes.NewRFC3339Null()
	}
	return value
}

// applyOrganizationSecretRead overlays what Port returned on a resource model that already holds the planned or
// prior configuration values.
func applyOrganizationSecretRead(model *organizationSecretResourceModel, read organizationSecretReadModel) {
	model.SecretName = read.SecretName
	model.Description = read.Description
	model.CreatedAt = read.CreatedAt
	model.UpdatedAt = read.UpdatedAt
}

func expandOrganizationSecretCreate(plan organizationSecretResourceModel, config organizationSecretResourceModel) portclient.OrganizationSecretCreateRequest {
	req := portclient.OrganizationSecretCreateRequest{
		SecretName:  plan.SecretName.ValueString(),
		SecretValue: config.SecretValueWO.ValueString(),
	}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		description := plan.Description.ValueString()
		req.Description = &description
	}
	return req
}

// organizationSecretValueDue reports whether the planned counter differs from the stored one, which is the only
// signal to send the write-only value again.
func organizationSecretValueDue(plan, state organizationSecretResourceModel) bool {
	return !plan.SecretValueWOVersion.Equal(state.SecretValueWOVersion)
}

// expandOrganizationSecretPatch builds the PATCH body from the changed fields only. The value comes from the
// configuration (write-only values are null in plan and state) and is sent only when the counter changed and a
// value is configured. A removed description is cleared with an explicit empty string.
func expandOrganizationSecretPatch(plan, state, config organizationSecretResourceModel) portclient.OrganizationSecretUpdateRequest {
	var req portclient.OrganizationSecretUpdateRequest
	if !plan.Description.Equal(state.Description) {
		description := plan.Description.ValueString()
		req.Description = &description
	}
	if organizationSecretValueDue(plan, state) && !config.SecretValueWO.IsNull() && !config.SecretValueWO.IsUnknown() {
		value := config.SecretValueWO.ValueString()
		req.SecretValue = &value
	}
	return req
}

func validOrganizationSecretName(name string) bool {
	return len(name) >= 1 && len(name) <= 100 && organizationSecretNamePattern.MatchString(name)
}

// redactOrganizationSecretValue removes the configured secret value from text that may reach a diagnostic.
func redactOrganizationSecretValue(text, value string) string {
	if value == "" {
		return text
	}
	return strings.ReplaceAll(text, value, "***")
}

var organizationSecretScopes = map[string]string{
	"create": "create:secrets",
	"read":   "read:secrets",
	"update": "update:secrets",
	"delete": "delete:secrets",
}

// addOrganizationSecretError turns a client error into a diagnostic. operation is create, read, update or delete.
// The configured secret value is redacted from every message.
func addOrganizationSecretError(diags *diag.Diagnostics, operation, name string, err error, secretValue string) {
	summary := fmt.Sprintf("Error %s organization secret", map[string]string{
		"create": "creating", "read": "reading", "update": "updating", "delete": "deleting",
	}[operation])

	var apiErr *portclient.OrganizationSecretAPIError
	if !errors.As(err, &apiErr) {
		diags.AddError(summary, fmt.Sprintf("port_organization_secret %q: %s", name, redactOrganizationSecretValue(err.Error(), secretValue)))
		return
	}

	message := redactOrganizationSecretValue(apiErr.Message, secretValue)
	detail := fmt.Sprintf("port_organization_secret %q: Port returned HTTP %d: %s", name, apiErr.StatusCode, message)
	if apiErr.TraceID != "" {
		detail += fmt.Sprintf(" (trace_id=%s)", apiErr.TraceID)
	}
	writing := operation == "create" || operation == "update"

	switch {
	case apiErr.StatusCode == 413 && writing:
		diags.AddAttributeError(path.Root("secret_value_wo"), summary,
			detail+" The request exceeds Port's request size limit (1 MiB); use a smaller value.")
	case (apiErr.StatusCode == 400 || apiErr.StatusCode == 422) && writing:
		lower := strings.ToLower(message)
		switch {
		case strings.Contains(lower, "secretvalue"):
			diags.AddAttributeError(path.Root("secret_value_wo"), summary, detail)
		case strings.Contains(lower, "description"):
			diags.AddAttributeError(path.Root("description"), summary, detail)
		case strings.Contains(lower, "secretname"):
			diags.AddAttributeError(path.Root("secret_name"), summary, detail)
		default:
			diags.AddError(summary, detail)
		}
	case apiErr.StatusCode == 403:
		diags.AddError(summary, detail+fmt.Sprintf(" The Port credentials need the %s scope.", organizationSecretScopes[operation]))
	default:
		diags.AddError(summary, detail)
	}
}
