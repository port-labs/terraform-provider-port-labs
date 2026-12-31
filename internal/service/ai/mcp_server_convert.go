// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// mcpServerOAuthModel is the oauth_config object of the port_mcp_server resource.
type mcpServerOAuthModel struct {
	ClientID     types.String `tfsdk:"client_id"`
	ClientSecret types.String `tfsdk:"client_secret"`
	Scope        types.String `tfsdk:"scope"`
	GrantType    types.String `tfsdk:"grant_type"`
}

// mcpServerModel is the state of the port_mcp_server resource.
type mcpServerModel struct {
	Identifier   types.String         `tfsdk:"identifier"`
	Title        types.String         `tfsdk:"title"`
	Icon         types.String         `tfsdk:"icon"`
	Teams        types.Set            `tfsdk:"teams"`
	URL          types.String         `tfsdk:"url"`
	Description  types.String         `tfsdk:"description"`
	AllowedTools types.Set            `tfsdk:"allowed_tools"`
	Exposed      types.Bool           `tfsdk:"exposed"`
	Headers      types.Map            `tfsdk:"headers"`
	OAuthConfig  *mcpServerOAuthModel `tfsdk:"oauth_config"`
	CreatedAt    timetypes.RFC3339    `tfsdk:"created_at"`
	CreatedBy    types.String         `tfsdk:"created_by"`
	UpdatedAt    timetypes.RFC3339    `tfsdk:"updated_at"`
	UpdatedBy    types.String         `tfsdk:"updated_by"`
	Timeouts     timeouts.Value       `tfsdk:"timeouts"`
}

// mcpServerDataSourceOAuthModel is the oauth_config object of the data source: no credentials.
type mcpServerDataSourceOAuthModel struct {
	Scope     types.String `tfsdk:"scope"`
	GrantType types.String `tfsdk:"grant_type"`
}

// mcpServerDataSourceModel is the data source model; it has no headers and no OAuth credentials.
type mcpServerDataSourceModel struct {
	Identifier   types.String                   `tfsdk:"identifier"`
	Title        types.String                   `tfsdk:"title"`
	Icon         types.String                   `tfsdk:"icon"`
	Teams        types.Set                      `tfsdk:"teams"`
	URL          types.String                   `tfsdk:"url"`
	Description  types.String                   `tfsdk:"description"`
	AllowedTools types.Set                      `tfsdk:"allowed_tools"`
	Exposed      types.Bool                     `tfsdk:"exposed"`
	OAuthConfig  *mcpServerDataSourceOAuthModel `tfsdk:"oauth_config"`
	CreatedAt    timetypes.RFC3339              `tfsdk:"created_at"`
	CreatedBy    types.String                   `tfsdk:"created_by"`
	UpdatedAt    timetypes.RFC3339              `tfsdk:"updated_at"`
	UpdatedBy    types.String                   `tfsdk:"updated_by"`
}

// mcpServerIdentityModel is the resource identity.
type mcpServerIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}

// mcpServerStringValue maps an API string to state: empty or absent is null.
func mcpServerStringValue(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func mcpServerStringPtrValue(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return mcpServerStringValue(*s)
}

func mcpServerTimeValue(s string) (timetypes.RFC3339, diag.Diagnostics) {
	if s == "" {
		return timetypes.NewRFC3339Null(), nil
	}
	return timetypes.NewRFC3339Value(s)
}

// flattenMcpServer is the one state writer for Create, Read, Update, Import and the data source. It maps the
// values Port adds on its own ({}, [], null, "") to null, except allowed_tools which is always a known set. It
// leaves timeouts untouched.
func flattenMcpServer(ctx context.Context, e *portclient.MCPServerEntity, m *mcpServerModel) diag.Diagnostics {
	var diags diag.Diagnostics
	if e.Identifier != "" {
		m.Identifier = types.StringValue(e.Identifier)
	}
	m.Title = mcpServerStringValue(e.Title)
	m.Icon = mcpServerStringValue(e.Icon)

	if len(e.Team) == 0 {
		m.Teams = types.SetNull(types.StringType)
	} else {
		teams, d := types.SetValueFrom(ctx, types.StringType, []string(e.Team))
		diags.Append(d...)
		m.Teams = teams
	}

	props := e.Properties
	m.URL = types.StringValue(props.URL)
	m.Description = mcpServerStringPtrValue(props.Description)

	tools := props.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	allowed, d := types.SetValueFrom(ctx, types.StringType, tools)
	diags.Append(d...)
	m.AllowedTools = allowed

	if props.Exposed == nil {
		m.Exposed = types.BoolNull()
	} else {
		m.Exposed = types.BoolValue(*props.Exposed)
	}

	if len(props.Headers) == 0 {
		m.Headers = types.MapNull(types.StringType)
	} else {
		headers, d := types.MapValueFrom(ctx, types.StringType, props.Headers)
		diags.Append(d...)
		m.Headers = headers
	}

	m.OAuthConfig = nil
	if oauth := props.OAuthConfig; oauth != nil {
		flat := &mcpServerOAuthModel{
			ClientID:     mcpServerStringPtrValue(oauth.ClientID),
			ClientSecret: mcpServerStringPtrValue(oauth.ClientSecret),
			Scope:        mcpServerStringPtrValue(oauth.Scope),
			GrantType:    mcpServerStringPtrValue(oauth.GrantType),
		}
		if !flat.ClientID.IsNull() || !flat.ClientSecret.IsNull() || !flat.Scope.IsNull() || !flat.GrantType.IsNull() {
			m.OAuthConfig = flat
		}
	}

	createdAt, d := mcpServerTimeValue(e.CreatedAt)
	diags.Append(d...)
	m.CreatedAt = createdAt
	updatedAt, d := mcpServerTimeValue(e.UpdatedAt)
	diags.Append(d...)
	m.UpdatedAt = updatedAt
	m.CreatedBy = mcpServerStringValue(e.CreatedBy)
	m.UpdatedBy = mcpServerStringValue(e.UpdatedBy)
	return diags
}

// mcpServerDataSourceFromModel copies a flattened model without headers and OAuth credentials.
func mcpServerDataSourceFromModel(m *mcpServerModel) mcpServerDataSourceModel {
	out := mcpServerDataSourceModel{
		Identifier:   m.Identifier,
		Title:        m.Title,
		Icon:         m.Icon,
		Teams:        m.Teams,
		URL:          m.URL,
		Description:  m.Description,
		AllowedTools: m.AllowedTools,
		Exposed:      m.Exposed,
		CreatedAt:    m.CreatedAt,
		CreatedBy:    m.CreatedBy,
		UpdatedAt:    m.UpdatedAt,
		UpdatedBy:    m.UpdatedBy,
	}
	if m.OAuthConfig != nil {
		out.OAuthConfig = &mcpServerDataSourceOAuthModel{Scope: m.OAuthConfig.Scope, GrantType: m.OAuthConfig.GrantType}
	}
	return out
}

// mcpServerSetString reports whether a value is configured: known and not null.
func mcpServerSetString(v types.String) bool { return !v.IsNull() && !v.IsUnknown() }

func mcpServerStringsOf(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	names := []string{}
	diags := set.ElementsAs(ctx, &names, false)
	sort.Strings(names)
	return names, diags
}

func mcpServerHeadersOf(ctx context.Context, m types.Map) (map[string]string, diag.Diagnostics) {
	headers := map[string]string{}
	diags := m.ElementsAs(ctx, &headers, false)
	return headers, diags
}

// mcpServerOAuthBody is the complete oauth_config object from a plan: configured children only. A grant_type
// that is still unknown in the plan keeps the prior value, so replacing the whole object never drops it; prior
// is nil on create, where Port applies its own default.
func mcpServerOAuthBody(o, prior *mcpServerOAuthModel) map[string]any {
	out := map[string]any{}
	if mcpServerSetString(o.ClientID) {
		out["client_id"] = o.ClientID.ValueString()
	}
	if mcpServerSetString(o.ClientSecret) {
		out["client_secret"] = o.ClientSecret.ValueString()
	}
	if mcpServerSetString(o.Scope) {
		out["scope"] = o.Scope.ValueString()
	}
	switch {
	case mcpServerSetString(o.GrantType):
		out["grant_type"] = o.GrantType.ValueString()
	case o.GrantType.IsUnknown() && prior != nil && mcpServerSetString(prior.GrantType):
		out["grant_type"] = prior.GrantType.ValueString()
	}
	return out
}

// expandMcpServerCreate builds the create body. Only configured keys are sent, so server defaults for
// allowed_tools, exposed and grant_type apply when they are omitted.
func expandMcpServerCreate(ctx context.Context, plan *mcpServerModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{"identifier": plan.Identifier.ValueString()}
	if mcpServerSetString(plan.Title) {
		body["title"] = plan.Title.ValueString()
	}
	if mcpServerSetString(plan.Icon) {
		body["icon"] = plan.Icon.ValueString()
	}
	if !plan.Teams.IsNull() && !plan.Teams.IsUnknown() {
		teams, d := mcpServerStringsOf(ctx, plan.Teams)
		diags.Append(d...)
		body["team"] = teams
	}

	props := map[string]any{"url": plan.URL.ValueString()}
	if mcpServerSetString(plan.Description) {
		props["description"] = plan.Description.ValueString()
	}
	if !plan.AllowedTools.IsNull() && !plan.AllowedTools.IsUnknown() {
		tools, d := mcpServerStringsOf(ctx, plan.AllowedTools)
		diags.Append(d...)
		props["allowed_tools"] = tools
	}
	if !plan.Exposed.IsNull() && !plan.Exposed.IsUnknown() {
		props["exposed"] = plan.Exposed.ValueBool()
	}
	if !plan.Headers.IsNull() && !plan.Headers.IsUnknown() {
		headers, d := mcpServerHeadersOf(ctx, plan.Headers)
		diags.Append(d...)
		props["headers"] = headers
	}
	if plan.OAuthConfig != nil {
		props["oauth_config"] = mcpServerOAuthBody(plan.OAuthConfig, nil)
	}
	body["properties"] = props
	return body, diags
}

// mcpServerOAuthChanged reports whether the planned oauth_config differs from state. A grant_type that is
// still unknown in the plan is a server default and never counts as a change.
func mcpServerOAuthChanged(plan, state *mcpServerOAuthModel) bool {
	if plan == nil || state == nil {
		return plan != state
	}
	if !plan.ClientID.Equal(state.ClientID) || !plan.ClientSecret.Equal(state.ClientSecret) || !plan.Scope.Equal(state.Scope) {
		return true
	}
	return !plan.GrantType.IsUnknown() && !plan.GrantType.IsNull() && !plan.GrantType.Equal(state.GrantType)
}

// expandMcpServerPatch builds the sparse PATCH body: only fields whose plan differs from state. A removed
// Optional value is null (or [] for teams). The body never carries the identifier. An empty body means no
// request is needed.
func expandMcpServerPatch(ctx context.Context, plan, state *mcpServerModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{}
	props := map[string]any{}

	if !plan.Title.Equal(state.Title) {
		if mcpServerSetString(plan.Title) {
			body["title"] = plan.Title.ValueString()
		} else {
			body["title"] = nil
		}
	}
	if !plan.Icon.Equal(state.Icon) {
		if mcpServerSetString(plan.Icon) {
			body["icon"] = plan.Icon.ValueString()
		} else {
			body["icon"] = nil
		}
	}
	if !plan.Teams.Equal(state.Teams) {
		if plan.Teams.IsNull() {
			body["team"] = []string{}
		} else {
			teams, d := mcpServerStringsOf(ctx, plan.Teams)
			diags.Append(d...)
			body["team"] = teams
		}
	}

	if !plan.URL.Equal(state.URL) {
		props["url"] = plan.URL.ValueString()
	}
	if !plan.Description.Equal(state.Description) {
		if mcpServerSetString(plan.Description) {
			props["description"] = plan.Description.ValueString()
		} else {
			props["description"] = nil
		}
	}
	if !plan.AllowedTools.IsUnknown() && !plan.AllowedTools.IsNull() && !plan.AllowedTools.Equal(state.AllowedTools) {
		tools, d := mcpServerStringsOf(ctx, plan.AllowedTools)
		diags.Append(d...)
		props["allowed_tools"] = tools
	}
	if !plan.Exposed.IsUnknown() && !plan.Exposed.IsNull() && !plan.Exposed.Equal(state.Exposed) {
		props["exposed"] = plan.Exposed.ValueBool()
	}
	if !plan.Headers.Equal(state.Headers) {
		if plan.Headers.IsNull() {
			props["headers"] = nil
		} else {
			headers, d := mcpServerHeadersOf(ctx, plan.Headers)
			diags.Append(d...)
			props["headers"] = headers
		}
	}
	if mcpServerOAuthChanged(plan.OAuthConfig, state.OAuthConfig) {
		if plan.OAuthConfig == nil {
			props["oauth_config"] = nil
		} else {
			props["oauth_config"] = mcpServerOAuthBody(plan.OAuthConfig, state.OAuthConfig)
		}
	}

	if len(props) > 0 {
		body["properties"] = props
	}
	return body, diags
}

// mcpServerKeepPriorComputed replaces every value that is still unknown in the plan with the prior state.
// It is used when an update changes no API field, so no request is sent.
func mcpServerKeepPriorComputed(plan, state *mcpServerModel) mcpServerModel {
	out := *plan
	if out.UpdatedAt.IsUnknown() {
		out.UpdatedAt = state.UpdatedAt
	}
	if out.UpdatedBy.IsUnknown() {
		out.UpdatedBy = state.UpdatedBy
	}
	if out.CreatedAt.IsUnknown() {
		out.CreatedAt = state.CreatedAt
	}
	if out.CreatedBy.IsUnknown() {
		out.CreatedBy = state.CreatedBy
	}
	if out.AllowedTools.IsUnknown() {
		out.AllowedTools = state.AllowedTools
	}
	if out.Exposed.IsUnknown() {
		out.Exposed = state.Exposed
	}
	if out.OAuthConfig != nil && out.OAuthConfig.GrantType.IsUnknown() {
		oauth := *out.OAuthConfig
		oauth.GrantType = types.StringNull()
		if state.OAuthConfig != nil {
			oauth.GrantType = state.OAuthConfig.GrantType
		}
		out.OAuthConfig = &oauth
	}
	return out
}

// mcpServerSecretValues lists the values that must never reach a diagnostic or a log: header values,
// client_id and client_secret.
func mcpServerSecretValues(ctx context.Context, m *mcpServerModel) []string {
	var out []string
	if m == nil {
		return out
	}
	if !m.Headers.IsNull() && !m.Headers.IsUnknown() {
		headers, _ := mcpServerHeadersOf(ctx, m.Headers)
		for _, v := range headers {
			out = append(out, v)
		}
	}
	if m.OAuthConfig != nil {
		if mcpServerSetString(m.OAuthConfig.ClientID) {
			out = append(out, m.OAuthConfig.ClientID.ValueString())
		}
		if mcpServerSetString(m.OAuthConfig.ClientSecret) {
			out = append(out, m.OAuthConfig.ClientSecret.ValueString())
		}
	}
	return out
}
