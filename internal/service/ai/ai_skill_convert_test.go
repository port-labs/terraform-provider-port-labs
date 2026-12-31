// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func aiSkillFilesList(t *testing.T, files ...aiSkillFileModel) types.List {
	t.Helper()
	list, diags := types.ListValueFrom(context.Background(), aiSkillFileObjectType, files)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return list
}

func TestAiSkillFlatten(t *testing.T) {
	ctx := context.Background()

	// The create response and the get response differ in shape: team as a string versus an array, empties as
	// null, "" or [], and extra keys only a GET returns.
	createResponse := aiSkillDecodeEntity(t, `{"identifier":"example","title":"","icon":null,"team":"","properties":{"name":"example","description":"An example skill","instructions":null,"license":"","compatibility":null,"allowed_tools":null,"metadata":{},"files":[],"expose_through_port_ai":true,"expose_through_port_mcp":true}}`)
	getResponse := aiSkillDecodeEntity(t, `{"identifier":"example","blueprint":"_ai_skill","team":[],"relations":{"owner":"x"},"properties":{"name":"example","description":"An example skill","x_custom":"keep","expose_through_port_ai":true,"expose_through_port_mcp":true}}`)

	fromCreate := aiSkillModel{Timeouts: aiSkillNullTimeouts()}
	fromGet := aiSkillModel{Timeouts: aiSkillNullTimeouts()}
	if d := flattenAiSkill(ctx, createResponse, &fromCreate); d.HasError() {
		t.Fatal(d)
	}
	if d := flattenAiSkill(ctx, getResponse, &fromGet); d.HasError() {
		t.Fatal(d)
	}
	createRaw := aiSkillTestState(t, &fromCreate).Raw
	getRaw := aiSkillTestState(t, &fromGet).Raw
	if !createRaw.Equal(getRaw) {
		t.Fatalf("flatten(create response) != flatten(get response):\n%s\n%s", createRaw, getRaw)
	}

	for name, null := range map[string]bool{
		"title": fromGet.Title.IsNull(), "icon": fromGet.Icon.IsNull(), "teams": fromGet.Teams.IsNull(),
		"instructions": fromGet.Instructions.IsNull(), "license": fromGet.License.IsNull(),
		"compatibility": fromGet.Compatibility.IsNull(), "allowed_tools": fromGet.AllowedTools.IsNull(),
		"metadata": fromGet.Metadata.IsNull(), "files": fromGet.Files.IsNull(),
	} {
		if !null {
			t.Errorf("%s must be null for an empty server value", name)
		}
	}
	if fromGet.ExposeThroughPortAI.IsNull() || !fromGet.ExposeThroughPortAI.ValueBool() {
		t.Errorf("expose_through_port_ai = %s, want true", fromGet.ExposeThroughPortAI)
	}
	for _, bad := range []string{"\"null\"", "\"{}\"", "\"[]\""} {
		if strings.Contains(createRaw.String(), bad) {
			t.Errorf("state contains the string %s: %s", bad, createRaw)
		}
	}

	// A flag that Port does not return is null, never a guessed value.
	bare := aiSkillDecodeEntity(t, `{"identifier":"example","properties":{"name":"n","description":"d"}}`)
	var m aiSkillModel
	if d := flattenAiSkill(ctx, bare, &m); d.HasError() {
		t.Fatal(d)
	}
	if !m.ExposeThroughPortAI.IsNull() || !m.ExposeThroughPortMCP.IsNull() {
		t.Errorf("absent flags must be null, got %s and %s", m.ExposeThroughPortAI, m.ExposeThroughPortMCP)
	}
}

func TestAiSkillFlattenFull(t *testing.T) {
	full := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))

	if full.Teams.IsNull() || len(full.Teams.Elements()) != 1 {
		t.Errorf("teams = %s, want one team", full.Teams)
	}
	if want := `{"version":"1.2","count":3,"nested":{"a":[1,2]}}`; full.Metadata.ValueString() != want {
		t.Errorf("metadata = %s, want %s", full.Metadata.ValueString(), want)
	}
	var files []aiSkillFileModel
	if d := full.Files.ElementsAs(context.Background(), &files, false); d.HasError() {
		t.Fatal(d)
	}
	if len(files) != 2 || files[0].Path.ValueString() != "references/REFERENCE.md" || files[1].Path.ValueString() != "a.md" {
		t.Errorf("files must keep the response order, got %+v", files)
	}
	if files[1].Content.IsNull() || files[1].Content.ValueString() != "" {
		t.Errorf("an empty file content must stay an empty string, got %s", files[1].Content)
	}
	if got := full.Instructions.ValueString(); got != "# Steps\n\nDo the thing.\n" {
		t.Errorf("instructions = %q, want the value verbatim", got)
	}
	if full.ExposeThroughPortAI.ValueBool() || !full.ExposeThroughPortMCP.ValueBool() {
		t.Errorf("flags = %s %s, want false true", full.ExposeThroughPortAI, full.ExposeThroughPortMCP)
	}

	// Properties and relations the resource does not manage never enter state.
	raw := aiSkillTestState(t, &full).Raw.String()
	for _, foreign := range []string{"x_custom", "keep me", "owner", "someone"} {
		if strings.Contains(raw, foreign) {
			t.Errorf("state contains the unmanaged value %q: %s", foreign, raw)
		}
	}

	ds := aiSkillDataSourceFromModel(&full)
	if ds.Name.ValueString() != "example" || ds.Files.IsNull() || ds.Metadata.IsNull() {
		t.Errorf("data source model = %+v", ds)
	}
}

func TestAiSkillCreateBody(t *testing.T) {
	ctx := context.Background()

	minimal := aiSkillMinimalPlan("example")
	body, diags := expandAiSkillCreate(ctx, &minimal)
	if diags.HasError() {
		t.Fatal(diags)
	}
	raw, _ := json.Marshal(body)
	if want := `{"identifier":"example","properties":{"description":"An example skill","name":"example"}}`; string(raw) != want {
		t.Errorf("minimal create body = %s, want %s", raw, want)
	}

	full := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))
	body, diags = expandAiSkillCreate(ctx, &full)
	if diags.HasError() {
		t.Fatal(diags)
	}
	raw, _ = json.Marshal(body)
	for _, want := range []string{
		`"identifier":"example"`, `"title":"Example"`, `"icon":"Book"`, `"team":["platform"]`,
		`"name":"example"`, `"description":"An example skill"`, `"instructions":"# Steps\n\nDo the thing.\n"`,
		`"license":"Apache-2.0"`, `"compatibility":"Needs a shell"`, `"allowed_tools":"Read Grep"`,
		`"metadata":{"version":"1.2","count":3,"nested":{"a":[1,2]}}`,
		`"files":[{"content":"reference\n","path":"references/REFERENCE.md"},{"content":"","path":"a.md"}]`,
		`"expose_through_port_ai":false`, `"expose_through_port_mcp":true`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("full create body %s lacks %s", raw, want)
		}
	}
	for _, never := range []string{"relations", "x_custom", "upsert"} {
		if strings.Contains(string(raw), never) {
			t.Errorf("create body %s must not contain %s", raw, never)
		}
	}
}

func TestAiSkillPatchBody(t *testing.T) {
	ctx := context.Background()
	state := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))

	// planFor copies state the way Terraform plans an update: unchanged values stay, the server-defaulted
	// flags are unknown.
	planFor := func(change func(p *aiSkillModel)) aiSkillModel {
		p := state
		p.ExposeThroughPortAI = types.BoolUnknown()
		p.ExposeThroughPortMCP = types.BoolUnknown()
		change(&p)
		return p
	}
	cases := []struct {
		name   string
		change func(p *aiSkillModel)
		want   string
	}{
		{"nothing changed", func(*aiSkillModel) {}, "{}"},
		{"description", func(p *aiSkillModel) { p.Description = types.StringValue("new") }, `{"properties":{"description":"new"}}`},
		{"name", func(p *aiSkillModel) { p.Name = types.StringValue("other") }, `{"properties":{"name":"other"}}`},
		{"title", func(p *aiSkillModel) { p.Title = types.StringValue("New") }, `{"title":"New"}`},
		{"title removed", func(p *aiSkillModel) { p.Title = types.StringNull() }, `{"title":null}`},
		{"icon removed", func(p *aiSkillModel) { p.Icon = types.StringNull() }, `{"icon":null}`},
		{"teams removed", func(p *aiSkillModel) { p.Teams = types.SetNull(types.StringType) }, `{"team":[]}`},
		{"teams changed", func(p *aiSkillModel) {
			p.Teams = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("b"), types.StringValue("a")})
		}, `{"team":["a","b"]}`},
		{"instructions changed", func(p *aiSkillModel) { p.Instructions = types.StringValue("new\n") }, `{"properties":{"instructions":"new\n"}}`},
		{"instructions removed", func(p *aiSkillModel) { p.Instructions = types.StringNull() }, `{"properties":{"instructions":null}}`},
		{"license removed", func(p *aiSkillModel) { p.License = types.StringNull() }, `{"properties":{"license":null}}`},
		{"compatibility removed", func(p *aiSkillModel) { p.Compatibility = types.StringNull() }, `{"properties":{"compatibility":null}}`},
		{"allowed_tools removed", func(p *aiSkillModel) { p.AllowedTools = types.StringNull() }, `{"properties":{"allowed_tools":null}}`},
		{"metadata changed sends the complete object", func(p *aiSkillModel) {
			p.Metadata = jsontypes.NewNormalizedValue(`{"version":"2"}`)
		}, `{"properties":{"metadata":{"version":"2"}}}`},
		{"metadata with the same meaning is not a change", func(p *aiSkillModel) {
			p.Metadata = jsontypes.NewNormalizedValue(`{"nested":{"a":[1,2]},"count":3,"version":"1.2"}`)
		}, "{}"},
		{"metadata removed", func(p *aiSkillModel) { p.Metadata = jsontypes.NewNormalizedNull() }, `{"properties":{"metadata":null}}`},
		{"files changed sends the complete array", func(p *aiSkillModel) {
			p.Files = aiSkillFilesList(t, aiSkillFileModel{Path: types.StringValue("b.md"), Content: types.StringValue("x")})
		}, `{"properties":{"files":[{"content":"x","path":"b.md"}]}}`},
		{"files removed", func(p *aiSkillModel) { p.Files = types.ListNull(aiSkillFileObjectType) }, `{"properties":{"files":null}}`},
		{"flag changed", func(p *aiSkillModel) { p.ExposeThroughPortAI = types.BoolValue(true) }, `{"properties":{"expose_through_port_ai":true}}`},
		{"flag set to its stored value is not a change", func(p *aiSkillModel) { p.ExposeThroughPortMCP = types.BoolValue(true) }, "{}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := planFor(tc.change)
			body, diags := expandAiSkillPatch(ctx, &plan, &state)
			if diags.HasError() {
				t.Fatal(diags)
			}
			raw, _ := json.Marshal(body)
			if string(raw) != tc.want {
				t.Errorf("patch body = %s, want %s", raw, tc.want)
			}
			if _, ok := body["identifier"]; ok {
				t.Error("a patch body must never carry the identifier")
			}
		})
	}

	t.Run("unknown flags are never sent", func(t *testing.T) {
		plan := planFor(func(p *aiSkillModel) { p.Description = types.StringValue("new") })
		body, _ := expandAiSkillPatch(ctx, &plan, &state)
		raw, _ := json.Marshal(body)
		for _, key := range []string{"expose_through_port_ai", "expose_through_port_mcp"} {
			if strings.Contains(string(raw), key) {
				t.Errorf("patch body %s contains %s", raw, key)
			}
		}
	})

	t.Run("only keys of the managed set are ever named", func(t *testing.T) {
		plan := planFor(func(p *aiSkillModel) {
			p.Title, p.Icon, p.Teams = types.StringNull(), types.StringNull(), types.SetNull(types.StringType)
			p.Description, p.Name = types.StringValue("d"), types.StringValue("n")
			p.Instructions, p.License, p.Compatibility, p.AllowedTools = types.StringNull(), types.StringNull(), types.StringNull(), types.StringNull()
			p.Metadata, p.Files = jsontypes.NewNormalizedNull(), types.ListNull(aiSkillFileObjectType)
			p.ExposeThroughPortAI, p.ExposeThroughPortMCP = types.BoolValue(true), types.BoolValue(false)
		})
		body, _ := expandAiSkillPatch(ctx, &plan, &state)
		allowedTop := map[string]bool{"title": true, "icon": true, "team": true, "properties": true}
		for key := range body {
			if !allowedTop[key] {
				t.Errorf("patch names the top-level key %q", key)
			}
		}
		for key := range body["properties"].(map[string]any) {
			found := false
			for _, managed := range aiSkillManagedProperties {
				found = found || managed == key
			}
			if !found {
				t.Errorf("patch names the property %q, which is not managed", key)
			}
		}
	})
}

func TestAiSkillKeepPriorComputed(t *testing.T) {
	state := aiSkillStateModel(t, aiSkillDecodeEntity(t, aiSkillFullEntityJSON))
	plan := state
	plan.ExposeThroughPortAI = types.BoolUnknown()
	plan.ExposeThroughPortMCP = types.BoolUnknown()

	next := aiSkillKeepPriorComputed(&plan, &state)
	if !aiSkillTestState(t, &next).Raw.Equal(aiSkillTestState(t, &state).Raw) {
		t.Errorf("state after a no-op update must equal the prior state")
	}
}
