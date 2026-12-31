// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

const mcpServerTestSecretRef = "{{ .secrets[\"EXAMPLE_TOKEN\"] }}"

type mcpServerSeenRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type mcpServerRecorder struct {
	mu   sync.Mutex
	seen []mcpServerSeenRequest
}

func (r *mcpServerRecorder) all() []mcpServerSeenRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]mcpServerSeenRequest(nil), r.seen...)
}

func (r *mcpServerRecorder) count(method string) int {
	n := 0
	for _, s := range r.all() {
		if s.Method == method {
			n++
		}
	}
	return n
}

// newMcpServerTestClient serves handler behind a client with a static token (no auth request) and records
// every request.
func newMcpServerTestClient(t *testing.T, handler http.HandlerFunc) (*portclient.Client, *mcpServerRecorder) {
	t.Helper()
	rec := &mcpServerRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.seen = append(rec.seen, mcpServerSeenRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: string(body)})
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "static-token"), rec
}

func mcpServerPtr[T any](v T) *T { return &v }

// mcpServerEntityBody wraps an entity as Port answers a create, get or patch.
func mcpServerEntityBody(e *portclient.MCPServerEntity) string {
	raw, err := json.Marshal(map[string]any{"ok": true, "entity": e})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func mcpServerWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func mcpServerErrorBody(message string) string {
	raw, _ := json.Marshal(map[string]any{"ok": false, "error": "invalid_request", "message": message})
	return string(raw)
}

// mcpServerFullEntity is an entity with every attribute set.
func mcpServerFullEntity() *portclient.MCPServerEntity {
	return &portclient.MCPServerEntity{
		Identifier: "example",
		Title:      "Example",
		Icon:       "Server",
		Team:       portclient.MCPServerTeams{"platform"},
		Properties: portclient.MCPServerProperties{
			URL:          "https://mcp.example.com/mcp",
			Description:  mcpServerPtr("An example server"),
			AllowedTools: []string{"^read_.*"},
			Exposed:      mcpServerPtr(true),
			Headers:      map[string]string{"Authorization": "Bearer " + mcpServerTestSecretRef},
			OAuthConfig: &portclient.MCPServerOAuthConfig{
				ClientID:     mcpServerPtr(mcpServerTestSecretRef),
				ClientSecret: mcpServerPtr(mcpServerTestSecretRef),
				Scope:        mcpServerPtr("read"),
				GrantType:    mcpServerPtr("authorization_code"),
			},
		},
		CreatedAt: "2026-12-01T10:00:00.000Z",
		UpdatedAt: "2026-12-01T11:00:00.000Z",
		CreatedBy: "creator@example.com",
		UpdatedBy: "updater@example.com",
	}
}

func mcpServerNullTimeouts() timeouts.Value {
	return timeouts.Value{Object: types.ObjectNull(map[string]attr.Type{
		"create": types.StringType,
		"delete": types.StringType,
		"update": types.StringType,
	})}
}

// mcpServerMinimalPlan is the plan Terraform builds for a config with only identifier and url.
func mcpServerMinimalPlan(identifier, url string) mcpServerModel {
	return mcpServerModel{
		Identifier:   types.StringValue(identifier),
		Title:        types.StringNull(),
		Icon:         types.StringNull(),
		Teams:        types.SetNull(types.StringType),
		URL:          types.StringValue(url),
		Description:  types.StringNull(),
		AllowedTools: types.SetUnknown(types.StringType),
		Exposed:      types.BoolUnknown(),
		Headers:      types.MapNull(types.StringType),
		CreatedAt:    timetypes.NewRFC3339Unknown(),
		CreatedBy:    types.StringUnknown(),
		UpdatedAt:    timetypes.NewRFC3339Unknown(),
		UpdatedBy:    types.StringUnknown(),
		Timeouts:     mcpServerNullTimeouts(),
	}
}

// mcpServerStateModel flattens an entity into a state model with null timeouts.
func mcpServerStateModel(t *testing.T, e *portclient.MCPServerEntity) mcpServerModel {
	t.Helper()
	m := mcpServerModel{Timeouts: mcpServerNullTimeouts()}
	if diags := flattenMcpServer(context.Background(), e, &m); diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	return m
}

func mcpServerTestState(t *testing.T, m *mcpServerModel) tfsdk.State {
	t.Helper()
	st := tfsdk.State{Schema: mcpServerResourceSchema(context.Background())}
	if diags := st.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("state set: %v", diags)
	}
	return st
}

func mcpServerTestPlan(t *testing.T, m *mcpServerModel) tfsdk.Plan {
	t.Helper()
	p := tfsdk.Plan{Schema: mcpServerResourceSchema(context.Background())}
	if diags := p.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("plan set: %v", diags)
	}
	return p
}

func mcpServerNullState() tfsdk.State {
	s := mcpServerResourceSchema(context.Background())
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func mcpServerEmptyIdentity() *tfsdk.ResourceIdentity {
	s := mcpServerIdentitySchema()
	return &tfsdk.ResourceIdentity{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func mcpServerTestIdentity(t *testing.T, identifier string) *tfsdk.ResourceIdentity {
	t.Helper()
	id := mcpServerEmptyIdentity()
	if diags := id.Set(context.Background(), &mcpServerIdentityModel{Identifier: types.StringValue(identifier)}); diags.HasError() {
		t.Fatalf("identity set: %v", diags)
	}
	return id
}

func mcpServerIdentityOf(t *testing.T, id *tfsdk.ResourceIdentity) string {
	t.Helper()
	var m mcpServerIdentityModel
	if diags := id.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("identity get: %v", diags)
	}
	return m.Identifier.ValueString()
}

func mcpServerStateOf(t *testing.T, st tfsdk.State) mcpServerModel {
	t.Helper()
	var m mcpServerModel
	if diags := st.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	return m
}

func mcpServerDiagText(diags diag.Diagnostics) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Summary())
		b.WriteString(" ")
		b.WriteString(d.Detail())
		b.WriteString("\n")
	}
	return b.String()
}

func mcpServerRunCreate(t *testing.T, r *mcpServerResource, plan mcpServerModel) *resource.CreateResponse {
	t.Helper()
	resp := &resource.CreateResponse{State: mcpServerNullState(), Identity: mcpServerEmptyIdentity()}
	r.Create(context.Background(), resource.CreateRequest{Plan: mcpServerTestPlan(t, &plan)}, resp)
	return resp
}

func mcpServerRunRead(t *testing.T, r *mcpServerResource, state tfsdk.State, identity *tfsdk.ResourceIdentity) *resource.ReadResponse {
	t.Helper()
	resp := &resource.ReadResponse{State: state, Identity: identity}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
	return resp
}

func mcpServerRunUpdate(t *testing.T, r *mcpServerResource, plan, state mcpServerModel) *resource.UpdateResponse {
	t.Helper()
	prior := mcpServerTestState(t, &state)
	resp := &resource.UpdateResponse{State: prior, Identity: mcpServerTestIdentity(t, state.Identifier.ValueString())}
	r.Update(context.Background(), resource.UpdateRequest{Plan: mcpServerTestPlan(t, &plan), State: prior}, resp)
	return resp
}

func mcpServerRunDelete(t *testing.T, r *mcpServerResource, state mcpServerModel) *resource.DeleteResponse {
	t.Helper()
	st := mcpServerTestState(t, &state)
	resp := &resource.DeleteResponse{State: st}
	r.Delete(context.Background(), resource.DeleteRequest{State: st}, resp)
	return resp
}

func mcpServerRunImport(r *mcpServerResource, id string, identity *tfsdk.ResourceIdentity) *resource.ImportStateResponse {
	resp := &resource.ImportStateResponse{State: mcpServerNullState(), Identity: mcpServerEmptyIdentity()}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id, Identity: identity}, resp)
	return resp
}
