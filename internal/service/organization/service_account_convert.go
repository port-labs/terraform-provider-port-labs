// SPDX-License-Identifier: MPL-2.0

package organization

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// serviceAccountModel is the state of the port_service_account resource. It has no client secret attribute:
// client_id holds the client ID, which is not a secret, and credentials_secret_name holds only the name of the
// secrets the credentials are handed off to.
type serviceAccountModel struct {
	Identifier            types.String   `tfsdk:"identifier"`
	Title                 types.String   `tfsdk:"title"`
	PortRole              types.String   `tfsdk:"port_role"`
	ModeratedBlueprints   types.Set      `tfsdk:"moderated_blueprints"`
	ClientID              types.String   `tfsdk:"client_id"`
	Status                types.String   `tfsdk:"status"`
	CredentialsSecretName types.String   `tfsdk:"credentials_secret_name"`
	Timeouts              timeouts.Value `tfsdk:"timeouts"`
}

// serviceAccountDataSourceModel is the state of the port_service_account data source.
type serviceAccountDataSourceModel struct {
	Identifier types.String `tfsdk:"identifier"`
	Title      types.String `tfsdk:"title"`
	PortRole   types.String `tfsdk:"port_role"`
	Status     types.String `tfsdk:"status"`
}

// serviceAccountIdentityModel is the resource identity.
type serviceAccountIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}

// serviceAccountStringValue maps an API string to state: empty or absent is null.
func serviceAccountStringValue(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// serviceAccountModeratedBlueprintsValue maps the API list to state: null, empty and absent are one value (null),
// anything else is a set of the returned strings. Duplicates collapse, because a set cannot hold them.
func serviceAccountModeratedBlueprintsValue(blueprints []string) types.Set {
	if len(blueprints) == 0 {
		return types.SetNull(types.StringType)
	}
	elements := make([]attr.Value, 0, len(blueprints))
	seen := make(map[string]struct{}, len(blueprints))
	for _, b := range blueprints {
		if _, dup := seen[b]; dup {
			continue
		}
		seen[b] = struct{}{}
		elements = append(elements, types.StringValue(b))
	}
	// A set built from string elements of one type cannot fail.
	set, _ := types.SetValue(types.StringType, elements)
	return set
}

// flattenServiceAccount is the one state writer for Create, Read, Update, Import and the data source. It reads
// only the keys the resource owns (identifier, title, port_role, status, moderated_blueprints), so teams,
// relations and extension properties never enter state. It leaves client_id, credentials_secret_name and
// timeouts untouched: Port returns the client ID once, at creation, and a read never has it.
func flattenServiceAccount(e *portclient.ServiceAccountEntity, m *serviceAccountModel) {
	if e.Identifier != "" {
		m.Identifier = types.StringValue(e.Identifier)
	}
	m.Title = serviceAccountStringValue(e.Title)
	m.PortRole = serviceAccountStringValue(e.Properties.PortRole)
	m.Status = serviceAccountStringValue(e.Properties.Status)
	m.ModeratedBlueprints = serviceAccountModeratedBlueprintsValue(e.Properties.ModeratedBlueprints)
}

// serviceAccountDataSourceFromModel copies the flattened model into the data source model.
func serviceAccountDataSourceFromModel(m *serviceAccountModel) serviceAccountDataSourceModel {
	return serviceAccountDataSourceModel{Identifier: m.Identifier, Title: m.Title, PortRole: m.PortRole, Status: m.Status}
}

// serviceAccountBlueprintList returns the elements of a known, non-empty set of blueprint identifiers, sorted so
// the request body is stable. It returns nil for a null, unknown or empty set: those are never sent.
func serviceAccountBlueprintList(ctx context.Context, set types.Set) []string {
	if set.IsNull() || set.IsUnknown() {
		return nil
	}
	var out []string
	if diags := set.ElementsAs(ctx, &out, false); diags.HasError() || len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// expandServiceAccountCreate builds the create body: the identifier, the configured title, port_role and
// moderated_blueprints (the role and its blueprints travel in the same request), and the fixed port_type and
// status. It never sends team, icon or relations, and never a null or an empty list.
func expandServiceAccountCreate(ctx context.Context, plan *serviceAccountModel) map[string]any {
	properties := map[string]any{
		"port_type": portclient.ServiceAccountPortType,
		"status":    "Active",
	}
	if serviceAccountKnown(plan.PortRole) {
		properties["port_role"] = plan.PortRole.ValueString()
	}
	if blueprints := serviceAccountBlueprintList(ctx, plan.ModeratedBlueprints); blueprints != nil {
		properties["moderated_blueprints"] = blueprints
	}
	body := map[string]any{
		"identifier": plan.Identifier.ValueString(),
		"properties": properties,
	}
	if serviceAccountKnown(plan.Title) {
		body["title"] = plan.Title.ValueString()
	}
	return body
}

// expandServiceAccountPatch builds the sparse update: only title, port_role and moderated_blueprints, only when
// the planned value is known and differs from state (blueprints compare as sets). Every changed property goes
// into one properties map. An unconfigured attribute is never sent and no null or empty list is ever sent.
func expandServiceAccountPatch(ctx context.Context, plan, state *serviceAccountModel) map[string]any {
	body := map[string]any{}
	properties := map[string]any{}
	if serviceAccountKnown(plan.Title) && !plan.Title.Equal(state.Title) {
		body["title"] = plan.Title.ValueString()
	}
	if serviceAccountKnown(plan.PortRole) && !plan.PortRole.Equal(state.PortRole) {
		properties["port_role"] = plan.PortRole.ValueString()
	}
	if blueprints := serviceAccountBlueprintList(ctx, plan.ModeratedBlueprints); blueprints != nil && !plan.ModeratedBlueprints.Equal(state.ModeratedBlueprints) {
		properties["moderated_blueprints"] = blueprints
	}
	if len(properties) > 0 {
		body["properties"] = properties
	}
	return body
}

// serviceAccountKnown reports whether a planned string holds a value.
func serviceAccountKnown(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// serviceAccountKeepPriorComputed returns the plan with the computed values that the plan left unknown taken
// from the prior state, for an update that sends nothing.
func serviceAccountKeepPriorComputed(plan, state *serviceAccountModel) serviceAccountModel {
	next := *plan
	if next.Title.IsUnknown() {
		next.Title = state.Title
	}
	if next.PortRole.IsUnknown() {
		next.PortRole = state.PortRole
	}
	if next.Status.IsUnknown() {
		next.Status = state.Status
	}
	if next.ModeratedBlueprints.IsUnknown() {
		next.ModeratedBlueprints = state.ModeratedBlueprints
	}
	if next.ClientID.IsUnknown() {
		next.ClientID = state.ClientID
	}
	return next
}
