// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func mcpServerDecodeEntity(t *testing.T, raw string) *portclient.MCPServerEntity {
	t.Helper()
	var env struct {
		Entity *portclient.MCPServerEntity `json:"entity"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Entity == nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return env.Entity
}

func TestMcpServerFlatten(t *testing.T) {
	ctx := context.Background()

	createResponse := mcpServerDecodeEntity(t, "{\"ok\":true,\"entity\":{\"identifier\":\"example\",\"title\":\"\",\"icon\":null,\"team\":[],\"properties\":{\"url\":\"https://x.example.com/mcp\",\"description\":null,\"allowed_tools\":[],\"exposed\":false,\"headers\":{},\"oauth_config\":null},\"createdAt\":\"2026-12-01T10:00:00.000Z\",\"updatedAt\":\"2026-12-01T10:00:00.000Z\",\"createdBy\":\"a@example.com\",\"updatedBy\":\"a@example.com\"}}")
	getResponse := mcpServerDecodeEntity(t, "{\"ok\":true,\"entity\":{\"identifier\":\"example\",\"blueprint\":\"_mcp_server\",\"properties\":{\"url\":\"https://x.example.com/mcp\",\"allowed_tools\":[],\"exposed\":false,\"oauth_config\":{}},\"createdAt\":\"2026-12-01T10:00:00.000Z\",\"updatedAt\":\"2026-12-01T10:00:00.000Z\",\"createdBy\":\"a@example.com\",\"updatedBy\":\"a@example.com\"}}")

	fromCreate := mcpServerModel{Timeouts: mcpServerNullTimeouts()}
	fromGet := mcpServerModel{Timeouts: mcpServerNullTimeouts()}
	if d := flattenMcpServer(ctx, createResponse, &fromCreate); d.HasError() {
		t.Fatal(d)
	}
	if d := flattenMcpServer(ctx, getResponse, &fromGet); d.HasError() {
		t.Fatal(d)
	}

	createRaw := mcpServerTestState(t, &fromCreate).Raw
	getRaw := mcpServerTestState(t, &fromGet).Raw
	if !createRaw.Equal(getRaw) {
		t.Fatalf("flatten(create response) != flatten(get response):\n%s\n%s", createRaw, getRaw)
	}

	for name, null := range map[string]bool{
		"title":        fromGet.Title.IsNull(),
		"icon":         fromGet.Icon.IsNull(),
		"teams":        fromGet.Teams.IsNull(),
		"description":  fromGet.Description.IsNull(),
		"headers":      fromGet.Headers.IsNull(),
		"oauth_config": fromGet.OAuthConfig == nil,
	} {
		if !null {
			t.Errorf("%s must be null for an empty server value", name)
		}
	}
	if fromGet.AllowedTools.IsNull() || fromGet.AllowedTools.IsUnknown() || len(fromGet.AllowedTools.Elements()) != 0 {
		t.Errorf("allowed_tools = %s, want a known empty set", fromGet.AllowedTools)
	}
	if fromGet.Exposed.IsNull() || fromGet.Exposed.ValueBool() {
		t.Errorf("exposed = %s, want false", fromGet.Exposed)
	}
	if strings.Contains(createRaw.String(), "\"null\"") {
		t.Errorf("state contains the string \"null\": %s", createRaw)
	}
	if fromGet.CreatedAt.IsNull() || fromGet.UpdatedAt.IsNull() {
		t.Error("timestamps must be parsed")
	}
}

func TestMcpServerCreateBody(t *testing.T) {
	ctx := context.Background()

	minimal := mcpServerMinimalPlan("example", "https://x.example.com/mcp")
	body, diags := expandMcpServerCreate(ctx, &minimal)
	if diags.HasError() {
		t.Fatal(diags)
	}
	raw, _ := json.Marshal(body)
	if want := "{\"identifier\":\"example\",\"properties\":{\"url\":\"https://x.example.com/mcp\"}}"; string(raw) != want {
		t.Errorf("minimal create body = %s, want %s", raw, want)
	}

	full := mcpServerStateModel(t, mcpServerFullEntity())
	body, diags = expandMcpServerCreate(ctx, &full)
	if diags.HasError() {
		t.Fatal(diags)
	}
	raw, _ = json.Marshal(body)
	for _, want := range []string{
		"\"identifier\":\"example\"", "\"title\":\"Example\"", "\"icon\":\"Server\"", "\"team\":[\"platform\"]",
		"\"url\":\"https://mcp.example.com/mcp\"", "\"description\":\"An example server\"", "\"allowed_tools\":[\"^read_.*\"]",
		"\"exposed\":true", "\"headers\":{\"Authorization\":", "\"oauth_config\":{", "\"grant_type\":\"authorization_code\"",
		"\"client_id\":", "\"client_secret\":", "\"scope\":\"read\"",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("full create body %s lacks %s", raw, want)
		}
	}

	empty := mcpServerMinimalPlan("example", "https://x.example.com/mcp")
	empty.AllowedTools = types.SetValueMust(types.StringType, nil)
	body, _ = expandMcpServerCreate(ctx, &empty)
	raw, _ = json.Marshal(body)
	if !strings.Contains(string(raw), "\"allowed_tools\":[]") {
		t.Errorf("configured empty allowed_tools must be sent as [], got %s", raw)
	}
}

func TestMcpServerPatchBody(t *testing.T) {
	ctx := context.Background()
	state := mcpServerStateModel(t, mcpServerFullEntity())

	// planFor copies state the way Terraform plans an update: unchanged values stay, server-defaulted
	// Optional+Computed values and updated_* are unknown.
	planFor := func(change func(p *mcpServerModel)) mcpServerModel {
		p := state
		p.UpdatedAt = mcpServerMinimalPlan("x", "y").UpdatedAt
		p.UpdatedBy = types.StringUnknown()
		p.AllowedTools = types.SetUnknown(types.StringType)
		p.Exposed = types.BoolUnknown()
		if p.OAuthConfig != nil {
			oauth := *p.OAuthConfig
			oauth.GrantType = types.StringUnknown()
			p.OAuthConfig = &oauth
		}
		change(&p)
		return p
	}
	oauthWith := func(change func(o *mcpServerOAuthModel)) func(p *mcpServerModel) {
		return func(p *mcpServerModel) {
			o := *p.OAuthConfig
			change(&o)
			p.OAuthConfig = &o
		}
	}
	ref := mcpServerJSONEscape(mcpServerTestSecretRef)

	cases := []struct {
		name   string
		change func(p *mcpServerModel)
		want   string
	}{
		{"nothing changed", func(*mcpServerModel) {}, "{}"},
		{"description", func(p *mcpServerModel) { p.Description = types.StringValue("new") }, "{\"properties\":{\"description\":\"new\"}}"},
		{"url", func(p *mcpServerModel) { p.URL = types.StringValue("https://other.example.com/mcp") }, "{\"properties\":{\"url\":\"https://other.example.com/mcp\"}}"},
		{"title", func(p *mcpServerModel) { p.Title = types.StringValue("New") }, "{\"title\":\"New\"}"},
		{"title removed", func(p *mcpServerModel) { p.Title = types.StringNull() }, "{\"title\":null}"},
		{"icon removed", func(p *mcpServerModel) { p.Icon = types.StringNull() }, "{\"icon\":null}"},
		{"teams removed", func(p *mcpServerModel) { p.Teams = types.SetNull(types.StringType) }, "{\"team\":[]}"},
		{"teams changed", func(p *mcpServerModel) {
			p.Teams = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("b"), types.StringValue("a")})
		}, "{\"team\":[\"a\",\"b\"]}"},
		{"description removed", func(p *mcpServerModel) { p.Description = types.StringNull() }, "{\"properties\":{\"description\":null}}"},
		{"headers removed", func(p *mcpServerModel) { p.Headers = types.MapNull(types.StringType) }, "{\"properties\":{\"headers\":null}}"},
		{"headers changed sends the complete map", func(p *mcpServerModel) {
			p.Headers = types.MapValueMust(types.StringType, map[string]attr.Value{"X-One": types.StringValue("1"), "X-Two": types.StringValue("2")})
		}, "{\"properties\":{\"headers\":{\"X-One\":\"1\",\"X-Two\":\"2\"}}}"},
		{"oauth_config removed", func(p *mcpServerModel) { p.OAuthConfig = nil }, "{\"properties\":{\"oauth_config\":null}}"},
		{"oauth scope removed sends the complete object with the stored grant_type", oauthWith(func(o *mcpServerOAuthModel) { o.Scope = types.StringNull() }),
			"{\"properties\":{\"oauth_config\":{\"client_id\":\"" + ref + "\",\"client_secret\":\"" + ref + "\",\"grant_type\":\"authorization_code\"}}}"},
		{"grant_type unknown in plan, state set, scope changed keeps the stored grant_type", oauthWith(func(o *mcpServerOAuthModel) { o.Scope = types.StringValue("write") }),
			"{\"properties\":{\"oauth_config\":{\"client_id\":\"" + ref + "\",\"client_secret\":\"" + ref + "\",\"grant_type\":\"authorization_code\",\"scope\":\"write\"}}}"},
		{"grant_type configured and scope changed sends the configured grant_type", oauthWith(func(o *mcpServerOAuthModel) {
			o.Scope = types.StringValue("write")
			o.GrantType = types.StringValue("client_credentials")
		}),
			"{\"properties\":{\"oauth_config\":{\"client_id\":\"" + ref + "\",\"client_secret\":\"" + ref + "\",\"grant_type\":\"client_credentials\",\"scope\":\"write\"}}}"},
		{"exposed changed", func(p *mcpServerModel) { p.Exposed = types.BoolValue(false) }, "{\"properties\":{\"exposed\":false}}"},
		{"allowed_tools changed", func(p *mcpServerModel) {
			p.AllowedTools = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("^a$")})
		}, "{\"properties\":{\"allowed_tools\":[\"^a$\"]}}"},
		{"allowed_tools emptied", func(p *mcpServerModel) { p.AllowedTools = types.SetValueMust(types.StringType, nil) }, "{\"properties\":{\"allowed_tools\":[]}}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := planFor(tc.change)
			body, diags := expandMcpServerPatch(ctx, &plan, &state)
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

	t.Run("oauth_config added to a server without one leaves grant_type to Port", func(t *testing.T) {
		bare := state
		bare.OAuthConfig = nil
		plan := planFor(func(p *mcpServerModel) {
			p.OAuthConfig = &mcpServerOAuthModel{
				ClientID:     types.StringNull(),
				ClientSecret: types.StringNull(),
				Scope:        types.StringValue("read"),
				GrantType:    types.StringUnknown(),
			}
		})
		body, _ := expandMcpServerPatch(ctx, &plan, &bare)
		raw, _ := json.Marshal(body)
		if want := "{\"properties\":{\"oauth_config\":{\"scope\":\"read\"}}}"; string(raw) != want {
			t.Errorf("patch body = %s, want %s", raw, want)
		}
	})

	t.Run("unknown optional computed values are never sent", func(t *testing.T) {
		plan := planFor(func(p *mcpServerModel) { p.Description = types.StringValue("new") })
		body, _ := expandMcpServerPatch(ctx, &plan, &state)
		raw, _ := json.Marshal(body)
		for _, key := range []string{"allowed_tools", "exposed", "grant_type"} {
			if strings.Contains(string(raw), key) {
				t.Errorf("patch body %s contains %s", raw, key)
			}
		}
	})
}

func TestMcpServerKeepPriorComputed(t *testing.T) {
	state := mcpServerStateModel(t, mcpServerFullEntity())
	plan := state
	plan.UpdatedAt = mcpServerMinimalPlan("x", "y").UpdatedAt
	plan.UpdatedBy = types.StringUnknown()
	plan.AllowedTools = types.SetUnknown(types.StringType)
	plan.Exposed = types.BoolUnknown()
	oauth := *state.OAuthConfig
	oauth.GrantType = types.StringUnknown()
	plan.OAuthConfig = &oauth

	next := mcpServerKeepPriorComputed(&plan, &state)
	if !mcpServerTestState(t, &next).Raw.Equal(mcpServerTestState(t, &state).Raw) {
		t.Errorf("state after a no-op update must equal the prior state")
	}
}
