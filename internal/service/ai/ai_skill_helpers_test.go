// SPDX-License-Identifier: MPL-2.0

package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

type aiSkillSeenRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type aiSkillRecorder struct {
	mu   sync.Mutex
	seen []aiSkillSeenRequest
}

func (r *aiSkillRecorder) all() []aiSkillSeenRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]aiSkillSeenRequest(nil), r.seen...)
}

func (r *aiSkillRecorder) count(method string) int {
	n := 0
	for _, s := range r.all() {
		if s.Method == method {
			n++
		}
	}
	return n
}

// newAiSkillTestClient serves handler behind a client with a static token (no auth request) and records every
// request.
func newAiSkillTestClient(t *testing.T, handler http.HandlerFunc) (*portclient.Client, *aiSkillRecorder) {
	t.Helper()
	rec := &aiSkillRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.seen = append(rec.seen, aiSkillSeenRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: string(body)})
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "", "", "static-token"), rec
}

func aiSkillWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func aiSkillErrorBody(message string) string {
	return `{"ok":false,"error":"invalid_request","message":"` + strings.ReplaceAll(message, `"`, `\"`) + `"}`
}

// aiSkillFullEntityJSON is an entity with every managed property set, plus an extension property and a
// relation the resource does not manage. team is an array, as a GET returns it.
const aiSkillFullEntityJSON = `{"identifier":"example","title":"Example","icon":"Book","team":["platform"],"blueprint":"_ai_skill","relations":{"owner":"someone"},"properties":{"name":"example","description":"An example skill","instructions":"# Steps\n\nDo the thing.\n","license":"Apache-2.0","compatibility":"Needs a shell","allowed_tools":"Read Grep","metadata":{"version":"1.2","count":3,"nested":{"a":[1,2]}},"files":[{"path":"references/REFERENCE.md","content":"reference\n"},{"path":"a.md","content":""}],"expose_through_port_ai":false,"expose_through_port_mcp":true,"x_custom":"keep me"}}`

func aiSkillEntityBody(entityJSON string) string {
	return `{"ok":true,"entity":` + entityJSON + `}`
}

func aiSkillDecodeEntity(t *testing.T, entityJSON string) *portclient.AISkillEntity {
	t.Helper()
	// Decode through a client so the test uses the production decoder.
	c, _ := newAiSkillTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		aiSkillWriteJSON(w, http.StatusOK, aiSkillEntityBody(entityJSON))
	})
	e, err := c.GetAISkill(context.Background(), "x")
	if err != nil {
		t.Fatalf("decode %s: %v", entityJSON, err)
	}
	return e
}

func aiSkillNullTimeouts() timeouts.Value {
	return timeouts.Value{Object: types.ObjectNull(map[string]attr.Type{
		"create": types.StringType,
		"delete": types.StringType,
		"update": types.StringType,
	})}
}

// aiSkillMinimalPlan is the plan Terraform builds for a config with only identifier, name and description.
func aiSkillMinimalPlan(identifier string) aiSkillModel {
	return aiSkillModel{
		Identifier:           types.StringValue(identifier),
		Name:                 types.StringValue("example"),
		Description:          types.StringValue("An example skill"),
		Title:                types.StringNull(),
		Icon:                 types.StringNull(),
		Teams:                types.SetNull(types.StringType),
		Instructions:         types.StringNull(),
		License:              types.StringNull(),
		Compatibility:        types.StringNull(),
		AllowedTools:         types.StringNull(),
		Metadata:             jsontypes.NewNormalizedNull(),
		Files:                types.ListNull(aiSkillFileObjectType),
		ExposeThroughPortAI:  types.BoolUnknown(),
		ExposeThroughPortMCP: types.BoolUnknown(),
		Timeouts:             aiSkillNullTimeouts(),
	}
}

// aiSkillStateModel flattens an entity into a state model with null timeouts.
func aiSkillStateModel(t *testing.T, e *portclient.AISkillEntity) aiSkillModel {
	t.Helper()
	m := aiSkillModel{Timeouts: aiSkillNullTimeouts()}
	if diags := flattenAiSkill(context.Background(), e, &m); diags.HasError() {
		t.Fatalf("flatten: %v", diags)
	}
	return m
}

func aiSkillTestState(t *testing.T, m *aiSkillModel) tfsdk.State {
	t.Helper()
	st := tfsdk.State{Schema: aiSkillResourceSchema(context.Background())}
	if diags := st.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("state set: %v", diags)
	}
	return st
}

func aiSkillTestPlan(t *testing.T, m *aiSkillModel) tfsdk.Plan {
	t.Helper()
	p := tfsdk.Plan{Schema: aiSkillResourceSchema(context.Background())}
	if diags := p.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("plan set: %v", diags)
	}
	return p
}

func aiSkillNullState() tfsdk.State {
	s := aiSkillResourceSchema(context.Background())
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func aiSkillEmptyIdentity() *tfsdk.ResourceIdentity {
	s := aiSkillIdentitySchema()
	return &tfsdk.ResourceIdentity{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func aiSkillTestIdentity(t *testing.T, identifier string) *tfsdk.ResourceIdentity {
	t.Helper()
	id := aiSkillEmptyIdentity()
	if diags := id.Set(context.Background(), &aiSkillIdentityModel{Identifier: types.StringValue(identifier)}); diags.HasError() {
		t.Fatalf("identity set: %v", diags)
	}
	return id
}

func aiSkillIdentityOf(t *testing.T, id *tfsdk.ResourceIdentity) string {
	t.Helper()
	var m aiSkillIdentityModel
	if diags := id.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("identity get: %v", diags)
	}
	return m.Identifier.ValueString()
}

func aiSkillStateOf(t *testing.T, st tfsdk.State) aiSkillModel {
	t.Helper()
	var m aiSkillModel
	if diags := st.Get(context.Background(), &m); diags.HasError() {
		t.Fatalf("state get: %v", diags)
	}
	return m
}

func aiSkillDiagText(diags diag.Diagnostics) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Summary())
		b.WriteString(" ")
		b.WriteString(d.Detail())
		b.WriteString("\n")
	}
	return b.String()
}

func aiSkillRunCreate(t *testing.T, r *aiSkillResource, plan aiSkillModel) *resource.CreateResponse {
	t.Helper()
	resp := &resource.CreateResponse{State: aiSkillNullState(), Identity: aiSkillEmptyIdentity()}
	r.Create(context.Background(), resource.CreateRequest{Plan: aiSkillTestPlan(t, &plan)}, resp)
	return resp
}

func aiSkillRunRead(t *testing.T, r *aiSkillResource, state tfsdk.State, identity *tfsdk.ResourceIdentity) *resource.ReadResponse {
	t.Helper()
	resp := &resource.ReadResponse{State: state, Identity: identity}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
	return resp
}

func aiSkillRunUpdate(t *testing.T, r *aiSkillResource, plan, state aiSkillModel) *resource.UpdateResponse {
	t.Helper()
	prior := aiSkillTestState(t, &state)
	resp := &resource.UpdateResponse{State: prior, Identity: aiSkillTestIdentity(t, state.Identifier.ValueString())}
	r.Update(context.Background(), resource.UpdateRequest{Plan: aiSkillTestPlan(t, &plan), State: prior}, resp)
	return resp
}

func aiSkillRunDelete(t *testing.T, r *aiSkillResource, state aiSkillModel) *resource.DeleteResponse {
	t.Helper()
	st := aiSkillTestState(t, &state)
	resp := &resource.DeleteResponse{State: st}
	r.Delete(context.Background(), resource.DeleteRequest{State: st}, resp)
	return resp
}

func aiSkillRunImport(r *aiSkillResource, id string, identity *tfsdk.ResourceIdentity) *resource.ImportStateResponse {
	resp := &resource.ImportStateResponse{State: aiSkillNullState(), Identity: aiSkillEmptyIdentity()}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id, Identity: identity}, resp)
	return resp
}
