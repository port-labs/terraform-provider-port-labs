// SPDX-License-Identifier: MPL-2.0

package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// webhookRecordedRequest is one request the provider sent to the recorded Port stand-in of a unit test or probe.
type webhookRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// webhookFakePort is one small handler that replays recorded Port answers for unit tests and probes: a map of webhooks,
// a shallow PATCH merge and the envelope Port answers with. It never returns the secret, like Port.
type webhookFakePort struct {
	mu          sync.Mutex
	hooks       map[string]map[string]any
	requests    []webhookRecordedRequest
	envelopeKey string
	noIdentity  bool
	postStatus  int
	getStatus   int
	view        func(map[string]any) map[string]any
	writes      int
	nextID      int
}

func newWebhookFakePort() *webhookFakePort {
	return &webhookFakePort{hooks: map[string]map[string]any{}, envelopeKey: "integration"}
}

func (f *webhookFakePort) answer(hook map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range hook {
		out[key] = value
	}
	if security, ok := out["security"].(map[string]any); ok {
		stripped := map[string]any{}
		for key, value := range security {
			if key != "secret" && value != nil {
				stripped[key] = value
			}
		}
		out["security"] = stripped
	}
	if f.view != nil {
		out = f.view(out)
	}
	return out
}

func (f *webhookFakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, webhookRecordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
	reply := func(status int, payload string) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Trace-Id", "trace-1")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}
	wrap := func(hook map[string]any) string {
		envelope := map[string]any{"ok": true}
		if f.envelopeKey == "" {
			for key, value := range hook {
				envelope[key] = value
			}
		} else {
			envelope[f.envelopeKey] = hook
		}
		encoded, _ := json.Marshal(envelope)
		return string(encoded)
	}
	if r.URL.Path == "/v1/webhooks" && r.Method == http.MethodPost {
		if f.postStatus != 0 {
			reply(f.postStatus, "{\"ok\":false,\"error\":\"server_error\",\"message\":\"boom\"}")
			return
		}
		id, _ := body["identifier"].(string)
		if id == "" {
			f.nextID++
			id = fmt.Sprintf("generated-%d", f.nextID)
		}
		if _, exists := f.hooks[id]; exists {
			reply(http.StatusConflict, "{\"ok\":false,\"error\":\"conflict\",\"message\":\"webhook exists\"}")
			return
		}
		f.writes++
		hook := map[string]any{"identifier": id, "webhookKey": "key-" + id, "url": "https://ingest.example.test/key-" + id,
			"createdAt": "2026-01-02T03:04:05.000Z", "createdBy": "tester", "updatedAt": "2026-01-02T03:04:05.000Z", "updatedBy": "tester"}
		for key, value := range body {
			hook[key] = value
		}
		f.hooks[id] = hook
		answered := f.answer(hook)
		if f.noIdentity {
			delete(answered, "identifier")
		}
		reply(http.StatusCreated, wrap(answered))
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/webhooks/")
	hook, exists := f.hooks[id]
	if !strings.HasPrefix(r.URL.Path, "/v1/webhooks/") || !exists {
		reply(http.StatusNotFound, "{\"ok\":false,\"error\":\"not_found\",\"message\":\"webhook not found\"}")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if f.getStatus != 0 {
			reply(f.getStatus, "{\"ok\":false,\"error\":\"server_error\",\"message\":\"read boom\"}")
			return
		}
		reply(http.StatusOK, wrap(f.answer(hook)))
	case http.MethodPatch:
		f.writes++
		for key, value := range body {
			hook[key] = value
		}
		hook["updatedAt"] = fmt.Sprintf("2026-01-02T03:04:%02d.000Z", 5+f.writes)
		reply(http.StatusOK, wrap(f.answer(hook)))
	case http.MethodDelete:
		delete(f.hooks, id)
		reply(http.StatusOK, "{\"ok\":true}")
	default:
		reply(http.StatusMethodNotAllowed, "{\"ok\":false,\"error\":\"method\",\"message\":\"no\"}")
	}
}

func (f *webhookFakePort) log() []webhookRecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]webhookRecordedRequest(nil), f.requests...)
}

func (f *webhookFakePort) seed(hook map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := hook["webhookKey"]; !ok {
		hook["webhookKey"] = "key-" + fmt.Sprint(hook["identifier"])
		hook["url"] = "https://ingest.example.test/key-" + fmt.Sprint(hook["identifier"])
		hook["createdAt"], hook["createdBy"] = "2026-01-02T03:04:05.000Z", "tester"
		hook["updatedAt"], hook["updatedBy"] = "2026-01-02T03:04:05.000Z", "tester"
	}
	f.hooks[fmt.Sprint(hook["identifier"])] = hook
}

func (f *webhookFakePort) count(method string) int {
	n := 0
	for _, request := range f.log() {
		if request.Method == method {
			n++
		}
	}
	return n
}

// webhookTestClient starts the stand-in and returns a client for it. Probes clear the ambient credentials first.
func webhookTestClient(t *testing.T, handler http.Handler) *portclient.Client {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return portclient.NewClient(srv.URL, "id", "secret", "static-token")
}

func webhookNullModel() webhookModel {
	return webhookModel{
		Identifier: types.StringNull(), Title: types.StringNull(), Description: types.StringNull(), Icon: types.StringNull(),
		Enabled: types.BoolNull(), IntegrationType: types.StringNull(), Mappings: types.ListNull(webhookMappingObjectType()),
		Security: types.ObjectNull(webhookSecurityAttrTypes(true)), WebhookKey: types.StringNull(), URL: types.StringNull(),
		CreatedAt: timetypes.NewRFC3339Null(), CreatedBy: types.StringNull(), UpdatedAt: timetypes.NewRFC3339Null(), UpdatedBy: types.StringNull(),
	}
}

// webhookUnknownComputed returns a model as a create plan holds it: the computed attributes are unknown.
func webhookUnknownComputed(m webhookModel) webhookModel {
	if m.Identifier.IsNull() {
		m.Identifier = types.StringUnknown()
	}
	if m.Enabled.IsNull() {
		m.Enabled = types.BoolUnknown()
	}
	if m.IntegrationType.IsNull() {
		m.IntegrationType = types.StringUnknown()
	}
	m.WebhookKey, m.URL = types.StringUnknown(), types.StringUnknown()
	m.CreatedAt, m.UpdatedAt = timetypes.NewRFC3339Unknown(), timetypes.NewRFC3339Unknown()
	m.CreatedBy, m.UpdatedBy = types.StringUnknown(), types.StringUnknown()
	return m
}

func webhookTestOperation(operationType string, dependents types.Bool) types.Object {
	return webhookObject(webhookOperationAttrTypes(), map[string]attr.Value{"type": types.StringValue(operationType), "delete_dependents": dependents})
}

func webhookTestEntity(identifier string) webhookEntityModel {
	return webhookEntityModel{
		Identifier: types.StringValue(identifier), Title: types.StringNull(), Icon: types.StringNull(), Team: types.StringNull(),
		Properties: types.MapNull(types.StringType), Relations: types.MapNull(types.StringType),
	}
}

func webhookEntityObject(entity webhookEntityModel) types.Object {
	return webhookObject(webhookEntityAttrTypes(), map[string]attr.Value{
		"identifier": entity.Identifier, "title": entity.Title, "icon": entity.Icon, "team": entity.Team,
		"properties": entity.Properties, "relations": entity.Relations,
	})
}

func webhookTestMapping(blueprint string, entity webhookEntityModel) types.Object {
	return webhookObject(webhookMappingAttrTypes(), map[string]attr.Value{
		"blueprint": types.StringValue(blueprint), "filter": types.StringNull(), "items_to_parse": types.StringNull(),
		"operation": types.ObjectNull(webhookOperationAttrTypes()), "entity": webhookEntityObject(entity),
	})
}

func webhookTestMappings(mappings ...types.Object) types.List {
	elements := make([]attr.Value, len(mappings))
	for i, mapping := range mappings {
		elements[i] = mapping
	}
	return types.ListValueMust(webhookMappingObjectType(), elements)
}

func webhookTestStringMap(values map[string]string) types.Map {
	elements := map[string]attr.Value{}
	for key, value := range values {
		elements[key] = types.StringValue(value)
	}
	return types.MapValueMust(types.StringType, elements)
}

// webhookTestSecurity builds a security object; "" means null, version 0 means no counter.
func webhookTestSecurity(header, algorithm string, version int64) types.Object {
	str := func(value string) types.String {
		if value == "" {
			return types.StringNull()
		}
		return types.StringValue(value)
	}
	counter := types.Int64Null()
	if version > 0 {
		counter = types.Int64Value(version)
	}
	return webhookObject(webhookSecurityAttrTypes(true), map[string]attr.Value{
		"signature_header_name": str(header), "signature_algorithm": str(algorithm), "signature_prefix": types.StringNull(),
		"request_identifier_path": types.StringNull(), "secret_wo": types.StringNull(), "secret_wo_version": counter,
	})
}

// webhookConfigWithSecret is a configuration security object holding the write-only secret.
func webhookConfigWithSecret(header, algorithm string, version int64, secret string) types.Object {
	object := webhookTestSecurity(header, algorithm, version)
	attrs := object.Attributes()
	attrs["secret_wo"] = types.StringValue(secret)
	return webhookObject(webhookSecurityAttrTypes(true), attrs)
}

func webhookTestPlan(t *testing.T, model webhookModel) tfsdk.Plan {
	t.Helper()
	plan := tfsdk.Plan{Schema: webhookResourceSchema()}
	if diags := plan.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("plan set: %v", diags)
	}
	return plan
}

func webhookTestState(t *testing.T, model webhookModel) tfsdk.State {
	t.Helper()
	state := tfsdk.State{Schema: webhookResourceSchema()}
	if diags := state.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("state set: %v", diags)
	}
	return state
}

func webhookTestConfig(t *testing.T, model webhookModel) tfsdk.Config {
	t.Helper()
	plan := webhookTestPlan(t, model)
	return tfsdk.Config{Schema: webhookResourceSchema(), Raw: plan.Raw}
}

func webhookTestIdentity(t *testing.T) *tfsdk.ResourceIdentity {
	t.Helper()
	r := &webhookResource{}
	var resp resource.IdentitySchemaResponse
	r.IdentitySchema(context.Background(), resource.IdentitySchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("IdentitySchema: %v", resp.Diagnostics)
	}
	return &tfsdk.ResourceIdentity{Schema: resp.IdentitySchema}
}

// webhookTestCreate runs the real Create with a plan whose computed attributes are unknown and a configuration that
// holds the write-only secret.
func webhookTestCreate(t *testing.T, r *webhookResource, plan, config webhookModel) (*resource.CreateResponse, webhookModel) {
	t.Helper()
	ctx := context.Background()
	req := resource.CreateRequest{Plan: webhookTestPlan(t, webhookUnknownComputed(plan)), Config: webhookTestConfig(t, config)}
	resp := &resource.CreateResponse{State: tfsdk.State{Schema: webhookResourceSchema()}, Identity: webhookTestIdentity(t)}
	r.Create(ctx, req, resp)
	var state webhookModel
	if !resp.Diagnostics.HasError() {
		if diags := resp.State.Get(ctx, &state); diags.HasError() {
			t.Fatalf("create state: %v", diags)
		}
	}
	return resp, state
}

func webhookTestRead(t *testing.T, r *webhookResource, prior webhookModel) (*resource.ReadResponse, webhookModel) {
	t.Helper()
	ctx := context.Background()
	state := webhookTestState(t, prior)
	resp := &resource.ReadResponse{State: state, Identity: webhookTestIdentity(t)}
	r.Read(ctx, resource.ReadRequest{State: state}, resp)
	var out webhookModel
	if !resp.Diagnostics.HasError() && !resp.State.Raw.IsNull() {
		if diags := resp.State.Get(ctx, &out); diags.HasError() {
			t.Fatalf("read state: %v", diags)
		}
	}
	return resp, out
}

func webhookTestUpdate(t *testing.T, r *webhookResource, plan, prior, config webhookModel) (*resource.UpdateResponse, webhookModel) {
	t.Helper()
	ctx := context.Background()
	state := webhookTestState(t, prior)
	req := resource.UpdateRequest{Plan: webhookTestPlan(t, plan), State: state, Config: webhookTestConfig(t, config)}
	resp := &resource.UpdateResponse{State: state, Identity: webhookTestIdentity(t)}
	r.Update(ctx, req, resp)
	var out webhookModel
	if !resp.Diagnostics.HasError() {
		if diags := resp.State.Get(ctx, &out); diags.HasError() {
			t.Fatalf("update state: %v", diags)
		}
	}
	return resp, out
}
