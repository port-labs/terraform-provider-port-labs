// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const blueprintRelationReviewBlueprint = "svc"

// blueprintRelationReviewRequest is one request the provider sent to the fake Port API.
type blueprintRelationReviewRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// blueprintRelationFake is a small stateful Port: one blueprint whose relations map merges on PATCH, as
// observed (contract Q1-Q4, Q7). Filler adds what live Port adds on its own: null and empty title and
// description, and the unmodelled type and union fields.
type blueprintRelationFake struct {
	mu        sync.Mutex
	exists    bool
	filler    bool
	relations map[string]map[string]any
	requests  []blueprintRelationReviewRequest
}

func newBlueprintRelationFake() *blueprintRelationFake {
	return &blueprintRelationFake{exists: true, relations: map[string]map[string]any{}}
}

func (f *blueprintRelationFake) seed(key string, relation map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relations[key] = relation
}

func (f *blueprintRelationFake) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.relations[key]
	return ok
}

func (f *blueprintRelationFake) recorded() []blueprintRelationReviewRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]blueprintRelationReviewRequest(nil), f.requests...)
}

func (f *blueprintRelationFake) render() map[string]any {
	relations := map[string]any{}
	for key, stored := range f.relations {
		out := map[string]any{}
		for k, v := range stored {
			out[k] = v
		}
		if f.filler {
			if _, ok := out["title"]; !ok {
				out["title"] = nil
			}
			if _, ok := out["description"]; !ok {
				out["description"] = ""
			}
			out["type"] = "single"
			out["union"] = false
		}
		relations[key] = out
	}
	return map[string]any{"ok": true, "blueprint": map[string]any{
		"identifier":            blueprintRelationReviewBlueprint,
		"title":                 "Service",
		"schema":                map[string]any{"properties": map[string]any{}, "required": []any{}},
		"mirrorProperties":      map[string]any{},
		"calculationProperties": map[string]any{},
		"aggregationProperties": map[string]any{},
		"relations":             relations,
	}}
}

func (f *blueprintRelationFake) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	entry := blueprintRelationReviewRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &entry.Body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, entry)

	if r.URL.Path != "/v1/blueprints/"+blueprintRelationReviewBlueprint || !f.exists {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error":"not_found","message":"Blueprint was not found"}`)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch:
		relations, _ := entry.Body["relations"].(map[string]any)
		for key, value := range relations {
			object, isObject := value.(map[string]any)
			if !isObject {
				delete(f.relations, key)
				continue
			}
			merged := map[string]any{}
			for k, v := range f.relations[key] {
				merged[k] = v
			}
			for k, v := range object {
				merged[k] = v
			}
			f.relations[key] = merged
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = json.NewEncoder(w).Encode(f.render())
}

// blueprintRelationReviewServer starts the fake Port and returns a configured provider server (no Terraform
// binary, no Port credentials). Ambient credentials are cleared first.
func blueprintRelationReviewServer(t *testing.T, fake *blueprintRelationFake) tfprotov6.ProviderServer {
	t.Helper()
	for _, name := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
		t.Setenv(name, "")
	}
	api := httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(api.Close)

	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	providerType := blueprintRelationReviewSchemaResponse(t, server).Provider.ValueType()
	cfg := blueprintRelationReviewObject(providerType, map[string]tftypes.Value{
		"base_url": tftypes.NewValue(tftypes.String, api.URL),
		"token":    tftypes.NewValue(tftypes.String, "test-token"),
	})
	resp, err := server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{
		Config: blueprintRelationReviewDynamic(t, providerType, cfg),
	})
	if err != nil {
		t.Fatalf("ConfigureProvider: %v", err)
	}
	blueprintRelationReviewNoErrors(t, "ConfigureProvider", resp.Diagnostics)
	return server
}

func blueprintRelationReviewSchemaResponse(t *testing.T, server tfprotov6.ProviderServer) *tfprotov6.GetProviderSchemaResponse {
	t.Helper()
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	blueprintRelationReviewNoErrors(t, "GetProviderSchema", resp.Diagnostics)
	return resp
}

func blueprintRelationReviewResourceType(t *testing.T, server tfprotov6.ProviderServer) tftypes.Type {
	t.Helper()
	return blueprintRelationReviewSchemaResponse(t, server).ResourceSchemas["port_blueprint_relation"].ValueType()
}

func blueprintRelationReviewDataSourceType(t *testing.T, server tfprotov6.ProviderServer) tftypes.Type {
	t.Helper()
	return blueprintRelationReviewSchemaResponse(t, server).DataSourceSchemas["port_blueprint_relation"].ValueType()
}

// blueprintRelationReviewObject builds an object of the given type; attributes not listed are null.
func blueprintRelationReviewObject(typ tftypes.Type, values map[string]tftypes.Value) tftypes.Value {
	objType := typ.(tftypes.Object)
	full := make(map[string]tftypes.Value, len(objType.AttributeTypes))
	for name, attrType := range objType.AttributeTypes {
		if v, ok := values[name]; ok {
			full[name] = v
			continue
		}
		full[name] = tftypes.NewValue(attrType, nil)
	}
	return tftypes.NewValue(typ, full)
}

func blueprintRelationReviewDynamic(t *testing.T, typ tftypes.Type, value tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

func blueprintRelationReviewNoErrors(t *testing.T, call string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", call, d.Summary, d.Detail)
		}
	}
}

func blueprintRelationReviewErrors(diags []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(out, "\n")
}

func blueprintRelationReviewAttributes(t *testing.T, typ tftypes.Type, dv *tfprotov6.DynamicValue) map[string]tftypes.Value {
	t.Helper()
	value, err := dv.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	attrs := map[string]tftypes.Value{}
	if value.IsNull() {
		return attrs
	}
	if err := value.As(&attrs); err != nil {
		t.Fatal(err)
	}
	return attrs
}

// blueprintRelationReviewState is one resource instance as the RPCs carry it.
type blueprintRelationReviewState struct {
	Attributes map[string]tftypes.Value
	Value      tftypes.Value
	Private    []byte
	Identity   *tfprotov6.ResourceIdentityData
}

// blueprintRelationReviewProposed mimics Terraform's proposed new state: configured values, with prior values
// kept for Computed attributes the configuration leaves null.
func blueprintRelationReviewProposed(typ tftypes.Type, prior tftypes.Value, config map[string]tftypes.Value) tftypes.Value {
	merged := map[string]tftypes.Value{}
	for k, v := range config {
		merged[k] = v
	}
	if !prior.IsNull() {
		var priorAttrs map[string]tftypes.Value
		_ = prior.As(&priorAttrs)
		for _, name := range []string{"title", "description", "many", "required"} {
			if _, ok := merged[name]; !ok {
				merged[name] = priorAttrs[name]
			}
		}
	}
	return blueprintRelationReviewObject(typ, merged)
}

// blueprintRelationReviewApply runs the real PlanResourceChange and ApplyResourceChange for a create (prior is
// nil), an update (prior set, config set) or a destroy (config nil).
func blueprintRelationReviewApply(t *testing.T, server tfprotov6.ProviderServer, prior *blueprintRelationReviewState, config map[string]tftypes.Value) (planned map[string]tftypes.Value, applied *blueprintRelationReviewState, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	ctx := context.Background()
	typ := blueprintRelationReviewResourceType(t, server)
	null := tftypes.NewValue(typ, nil)
	priorValue, priorPrivate := null, []byte(nil)
	var priorIdentity *tfprotov6.ResourceIdentityData
	if prior != nil {
		priorValue, priorPrivate, priorIdentity = prior.Value, prior.Private, prior.Identity
	}
	cfg, proposed := null, null
	if config != nil {
		cfg = blueprintRelationReviewObject(typ, config)
		proposed = blueprintRelationReviewProposed(typ, priorValue, config)
	}

	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint_relation",
		PriorState:       blueprintRelationReviewDynamic(t, typ, priorValue),
		ProposedNewState: blueprintRelationReviewDynamic(t, typ, proposed),
		Config:           blueprintRelationReviewDynamic(t, typ, cfg),
		PriorPrivate:     priorPrivate,
		PriorIdentity:    priorIdentity,
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	blueprintRelationReviewNoErrors(t, "PlanResourceChange", plan.Diagnostics)

	apply, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:        "port_blueprint_relation",
		PriorState:      blueprintRelationReviewDynamic(t, typ, priorValue),
		PlannedState:    plan.PlannedState,
		Config:          blueprintRelationReviewDynamic(t, typ, cfg),
		PlannedPrivate:  plan.PlannedPrivate,
		PlannedIdentity: priorIdentity,
	})
	if err != nil {
		t.Fatalf("ApplyResourceChange: %v", err)
	}
	newValue, err := apply.NewState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	return blueprintRelationReviewAttributes(t, typ, plan.PlannedState), &blueprintRelationReviewState{
		Attributes: blueprintRelationReviewAttributes(t, typ, apply.NewState),
		Value:      newValue,
		Private:    apply.Private,
		Identity:   apply.NewIdentity,
	}, apply.Diagnostics
}

func blueprintRelationReviewMustApply(t *testing.T, server tfprotov6.ProviderServer, prior *blueprintRelationReviewState, config map[string]tftypes.Value) (map[string]tftypes.Value, *blueprintRelationReviewState) {
	t.Helper()
	planned, applied, diags := blueprintRelationReviewApply(t, server, prior, config)
	blueprintRelationReviewNoErrors(t, "ApplyResourceChange", diags)
	return planned, applied
}

func blueprintRelationReviewRead(t *testing.T, server tfprotov6.ProviderServer, state *blueprintRelationReviewState) (*blueprintRelationReviewState, []*tfprotov6.Diagnostic) {
	t.Helper()
	typ := blueprintRelationReviewResourceType(t, server)
	resp, err := server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:        "port_blueprint_relation",
		CurrentState:    blueprintRelationReviewDynamic(t, typ, state.Value),
		Private:         state.Private,
		CurrentIdentity: state.Identity,
	})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	value, err := resp.NewState.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	return &blueprintRelationReviewState{
		Attributes: blueprintRelationReviewAttributes(t, typ, resp.NewState),
		Value:      value,
		Private:    resp.Private,
		Identity:   resp.NewIdentity,
	}, resp.Diagnostics
}

func blueprintRelationReviewImport(t *testing.T, server tfprotov6.ProviderServer, id string) *blueprintRelationReviewState {
	t.Helper()
	typ := blueprintRelationReviewResourceType(t, server)
	imported, err := server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_blueprint_relation",
		ID:       id,
	})
	if err != nil {
		t.Fatalf("ImportResourceState: %v", err)
	}
	blueprintRelationReviewNoErrors(t, "ImportResourceState", imported.Diagnostics)
	if len(imported.ImportedResources) != 1 {
		t.Fatalf("imported %d resources, want 1", len(imported.ImportedResources))
	}
	res := imported.ImportedResources[0]
	value, err := res.State.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	return &blueprintRelationReviewState{
		Attributes: blueprintRelationReviewAttributes(t, typ, res.State),
		Value:      value,
		Private:    res.Private,
		Identity:   res.Identity,
	}
}

func blueprintRelationReviewString(v string) tftypes.Value {
	return tftypes.NewValue(tftypes.String, v)
}

func blueprintRelationReviewBool(v bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, v) }

// blueprintRelationReviewConfig is a config with the three required attributes plus the extras given.
func blueprintRelationReviewConfig(identifier, target string, extra map[string]tftypes.Value) map[string]tftypes.Value {
	config := map[string]tftypes.Value{
		"blueprint":  blueprintRelationReviewString(blueprintRelationReviewBlueprint),
		"identifier": blueprintRelationReviewString(identifier),
		"target":     blueprintRelationReviewString(target),
	}
	for k, v := range extra {
		config[k] = v
	}
	return config
}

// blueprintRelationReviewEqual compares every attribute of two states.
func blueprintRelationReviewEqual(t *testing.T, label string, want, got map[string]tftypes.Value) {
	t.Helper()
	for name, w := range want {
		if !w.Equal(got[name]) {
			t.Errorf("%s: attribute %q = %s, want %s", label, name, got[name], w)
		}
	}
}
