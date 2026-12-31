// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// aiSkillFileModel is one element of the files attribute.
type aiSkillFileModel struct {
	Path    types.String `tfsdk:"path"`
	Content types.String `tfsdk:"content"`
}

// aiSkillModel is the state of the port_ai_skill resource.
type aiSkillModel struct {
	Identifier           types.String         `tfsdk:"identifier"`
	Name                 types.String         `tfsdk:"name"`
	Description          types.String         `tfsdk:"description"`
	Title                types.String         `tfsdk:"title"`
	Icon                 types.String         `tfsdk:"icon"`
	Teams                types.Set            `tfsdk:"teams"`
	Instructions         types.String         `tfsdk:"instructions"`
	License              types.String         `tfsdk:"license"`
	Compatibility        types.String         `tfsdk:"compatibility"`
	AllowedTools         types.String         `tfsdk:"allowed_tools"`
	Metadata             jsontypes.Normalized `tfsdk:"metadata"`
	Files                types.List           `tfsdk:"files"`
	ExposeThroughPortAI  types.Bool           `tfsdk:"expose_through_port_ai"`
	ExposeThroughPortMCP types.Bool           `tfsdk:"expose_through_port_mcp"`
	Timeouts             timeouts.Value       `tfsdk:"timeouts"`
}

// aiSkillDataSourceModel is the state of the port_ai_skill data source: the resource model without timeouts.
type aiSkillDataSourceModel struct {
	Identifier           types.String         `tfsdk:"identifier"`
	Name                 types.String         `tfsdk:"name"`
	Description          types.String         `tfsdk:"description"`
	Title                types.String         `tfsdk:"title"`
	Icon                 types.String         `tfsdk:"icon"`
	Teams                types.Set            `tfsdk:"teams"`
	Instructions         types.String         `tfsdk:"instructions"`
	License              types.String         `tfsdk:"license"`
	Compatibility        types.String         `tfsdk:"compatibility"`
	AllowedTools         types.String         `tfsdk:"allowed_tools"`
	Metadata             jsontypes.Normalized `tfsdk:"metadata"`
	Files                types.List           `tfsdk:"files"`
	ExposeThroughPortAI  types.Bool           `tfsdk:"expose_through_port_ai"`
	ExposeThroughPortMCP types.Bool           `tfsdk:"expose_through_port_mcp"`
}

// aiSkillIdentityModel is the resource identity.
type aiSkillIdentityModel struct {
	Identifier types.String `tfsdk:"identifier"`
}

var aiSkillFileAttrTypes = map[string]attr.Type{
	"path":    types.StringType,
	"content": types.StringType,
}

var aiSkillFileObjectType = types.ObjectType{AttrTypes: aiSkillFileAttrTypes}

// aiSkillStringValue maps an API string to state: empty or absent is null.
func aiSkillStringValue(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func aiSkillBoolValue(b *bool) types.Bool {
	if b == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*b)
}

// aiSkillMetadataValue maps the metadata property to state: absent, null and {} are null, anything else is
// the compact JSON Port returned.
func aiSkillMetadataValue(raw json.RawMessage) jsontypes.Normalized {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return jsontypes.NewNormalizedNull()
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err == nil && len(obj) == 0 {
		return jsontypes.NewNormalizedNull()
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return jsontypes.NewNormalizedValue(string(trimmed))
	}
	return jsontypes.NewNormalizedValue(compact.String())
}

// flattenAiSkill is the one state writer for Create, Read, Update, Import and the data source. It reads only
// the keys the resource manages, so extension properties and relations never enter state, and it maps the
// values Port adds on its own ({}, [], null, "") to null. It leaves timeouts untouched.
func flattenAiSkill(ctx context.Context, e *portclient.AISkillEntity, m *aiSkillModel) diag.Diagnostics {
	var diags diag.Diagnostics
	if e.Identifier != "" {
		m.Identifier = types.StringValue(e.Identifier)
	}
	m.Title = aiSkillStringValue(e.Title)
	m.Icon = aiSkillStringValue(e.Icon)

	if len(e.Team) == 0 {
		m.Teams = types.SetNull(types.StringType)
	} else {
		teams, d := types.SetValueFrom(ctx, types.StringType, []string(e.Team))
		diags.Append(d...)
		m.Teams = teams
	}

	props := e.Properties
	m.Name = types.StringValue(props.Name)
	m.Description = types.StringValue(props.Description)
	m.Instructions = aiSkillStringValue(props.Instructions)
	m.License = aiSkillStringValue(props.License)
	m.Compatibility = aiSkillStringValue(props.Compatibility)
	m.AllowedTools = aiSkillStringValue(props.AllowedTools)
	m.Metadata = aiSkillMetadataValue(props.Metadata)

	if len(props.Files) == 0 {
		m.Files = types.ListNull(aiSkillFileObjectType)
	} else {
		files := make([]aiSkillFileModel, 0, len(props.Files))
		for _, f := range props.Files {
			files = append(files, aiSkillFileModel{Path: types.StringValue(f.Path), Content: types.StringValue(f.Content)})
		}
		list, d := types.ListValueFrom(ctx, aiSkillFileObjectType, files)
		diags.Append(d...)
		m.Files = list
	}

	m.ExposeThroughPortAI = aiSkillBoolValue(props.ExposeThroughPortAI)
	m.ExposeThroughPortMCP = aiSkillBoolValue(props.ExposeThroughPortMCP)
	return diags
}

// aiSkillDataSourceFromModel copies a flattened model into the data source model.
func aiSkillDataSourceFromModel(m *aiSkillModel) aiSkillDataSourceModel {
	return aiSkillDataSourceModel{
		Identifier:           m.Identifier,
		Name:                 m.Name,
		Description:          m.Description,
		Title:                m.Title,
		Icon:                 m.Icon,
		Teams:                m.Teams,
		Instructions:         m.Instructions,
		License:              m.License,
		Compatibility:        m.Compatibility,
		AllowedTools:         m.AllowedTools,
		Metadata:             m.Metadata,
		Files:                m.Files,
		ExposeThroughPortAI:  m.ExposeThroughPortAI,
		ExposeThroughPortMCP: m.ExposeThroughPortMCP,
	}
}

// aiSkillSetString reports whether a value is configured: known and not null.
func aiSkillSetString(v types.String) bool { return !v.IsNull() && !v.IsUnknown() }

func aiSkillSetBool(v types.Bool) bool { return !v.IsNull() && !v.IsUnknown() }

func aiSkillTeamsOf(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	names := []string{}
	diags := set.ElementsAs(ctx, &names, false)
	sort.Strings(names)
	return names, diags
}

func aiSkillFilesBody(ctx context.Context, list types.List) ([]map[string]any, diag.Diagnostics) {
	var files []aiSkillFileModel
	diags := list.ElementsAs(ctx, &files, false)
	out := make([]map[string]any, 0, len(files))
	for _, f := range files {
		out = append(out, map[string]any{"path": f.Path.ValueString(), "content": f.Content.ValueString()})
	}
	return out, diags
}

func aiSkillMetadataBody(m jsontypes.Normalized) json.RawMessage {
	return json.RawMessage(m.ValueString())
}

// aiSkillMetadataEqual compares two metadata values by their JSON meaning.
func aiSkillMetadataEqual(ctx context.Context, a, b jsontypes.Normalized) bool {
	if a.IsNull() || b.IsNull() || a.IsUnknown() || b.IsUnknown() {
		return a.IsNull() == b.IsNull() && a.IsUnknown() == b.IsUnknown()
	}
	equal, _ := a.StringSemanticEquals(ctx, b)
	return equal
}

// expandAiSkillCreate builds the create body. Only configured keys are sent, so the server defaults for the
// two exposure flags apply when they are omitted. It never carries relations.
func expandAiSkillCreate(ctx context.Context, plan *aiSkillModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{"identifier": plan.Identifier.ValueString()}
	if aiSkillSetString(plan.Title) {
		body["title"] = plan.Title.ValueString()
	}
	if aiSkillSetString(plan.Icon) {
		body["icon"] = plan.Icon.ValueString()
	}
	if !plan.Teams.IsNull() && !plan.Teams.IsUnknown() {
		teams, d := aiSkillTeamsOf(ctx, plan.Teams)
		diags.Append(d...)
		body["team"] = teams
	}

	props := map[string]any{
		"name":        plan.Name.ValueString(),
		"description": plan.Description.ValueString(),
	}
	for key, v := range map[string]types.String{
		"instructions":  plan.Instructions,
		"license":       plan.License,
		"compatibility": plan.Compatibility,
		"allowed_tools": plan.AllowedTools,
	} {
		if aiSkillSetString(v) {
			props[key] = v.ValueString()
		}
	}
	if !plan.Metadata.IsNull() && !plan.Metadata.IsUnknown() {
		props["metadata"] = aiSkillMetadataBody(plan.Metadata)
	}
	if !plan.Files.IsNull() && !plan.Files.IsUnknown() {
		files, d := aiSkillFilesBody(ctx, plan.Files)
		diags.Append(d...)
		props["files"] = files
	}
	if aiSkillSetBool(plan.ExposeThroughPortAI) {
		props["expose_through_port_ai"] = plan.ExposeThroughPortAI.ValueBool()
	}
	if aiSkillSetBool(plan.ExposeThroughPortMCP) {
		props["expose_through_port_mcp"] = plan.ExposeThroughPortMCP.ValueBool()
	}
	body["properties"] = props
	return body, diags
}

// aiSkillPatchString adds a changed string property to props: the new value, or null when it was removed.
func aiSkillPatchString(props map[string]any, key string, plan, state types.String) {
	if plan.Equal(state) {
		return
	}
	if aiSkillSetString(plan) {
		props[key] = plan.ValueString()
	} else {
		props[key] = nil
	}
}

// expandAiSkillPatch builds the sparse PATCH body: only managed fields whose plan differs from state. A removed
// Optional value is null (or [] for teams). The body never carries the identifier and never names a key the
// resource does not manage. An empty body means no request is needed.
func expandAiSkillPatch(ctx context.Context, plan, state *aiSkillModel) (map[string]any, diag.Diagnostics) {
	var diags diag.Diagnostics
	body := map[string]any{}
	props := map[string]any{}

	if !plan.Title.Equal(state.Title) {
		if aiSkillSetString(plan.Title) {
			body["title"] = plan.Title.ValueString()
		} else {
			body["title"] = nil
		}
	}
	if !plan.Icon.Equal(state.Icon) {
		if aiSkillSetString(plan.Icon) {
			body["icon"] = plan.Icon.ValueString()
		} else {
			body["icon"] = nil
		}
	}
	if !plan.Teams.Equal(state.Teams) {
		if plan.Teams.IsNull() {
			body["team"] = []string{}
		} else {
			teams, d := aiSkillTeamsOf(ctx, plan.Teams)
			diags.Append(d...)
			body["team"] = teams
		}
	}

	if !plan.Name.Equal(state.Name) {
		props["name"] = plan.Name.ValueString()
	}
	if !plan.Description.Equal(state.Description) {
		props["description"] = plan.Description.ValueString()
	}
	aiSkillPatchString(props, "instructions", plan.Instructions, state.Instructions)
	aiSkillPatchString(props, "license", plan.License, state.License)
	aiSkillPatchString(props, "compatibility", plan.Compatibility, state.Compatibility)
	aiSkillPatchString(props, "allowed_tools", plan.AllowedTools, state.AllowedTools)

	if !aiSkillMetadataEqual(ctx, plan.Metadata, state.Metadata) {
		if plan.Metadata.IsNull() {
			props["metadata"] = nil
		} else {
			props["metadata"] = aiSkillMetadataBody(plan.Metadata)
		}
	}
	if !plan.Files.Equal(state.Files) {
		if plan.Files.IsNull() {
			props["files"] = nil
		} else {
			files, d := aiSkillFilesBody(ctx, plan.Files)
			diags.Append(d...)
			props["files"] = files
		}
	}
	// The exposure flags are server-defaulted: an unknown or removed flag is never sent.
	if aiSkillSetBool(plan.ExposeThroughPortAI) && !plan.ExposeThroughPortAI.Equal(state.ExposeThroughPortAI) {
		props["expose_through_port_ai"] = plan.ExposeThroughPortAI.ValueBool()
	}
	if aiSkillSetBool(plan.ExposeThroughPortMCP) && !plan.ExposeThroughPortMCP.Equal(state.ExposeThroughPortMCP) {
		props["expose_through_port_mcp"] = plan.ExposeThroughPortMCP.ValueBool()
	}

	if len(props) > 0 {
		body["properties"] = props
	}
	return body, diags
}

// aiSkillKeepPriorComputed replaces every value that is still unknown in the plan with the prior state. It is
// used when an update changes no API field, so no request is sent.
func aiSkillKeepPriorComputed(plan, state *aiSkillModel) aiSkillModel {
	out := *plan
	if out.ExposeThroughPortAI.IsUnknown() {
		out.ExposeThroughPortAI = state.ExposeThroughPortAI
	}
	if out.ExposeThroughPortMCP.IsUnknown() {
		out.ExposeThroughPortMCP = state.ExposeThroughPortMCP
	}
	return out
}
