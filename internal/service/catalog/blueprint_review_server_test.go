// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// blueprintFakePort is a small in-memory stand-in for the blueprint routes of Port, used only by the unit tests
// and probes: it fills the values Port fills on its own and merges PATCH bodies like Port does ([Observed] Q1-Q8).
type blueprintFakePort struct {
	mu         sync.Mutex
	blueprints map[string]map[string]any
	Requests   []blueprintFakeRequest
	// Filler adds the empty values and defaults Port adds to a response.
	Filler bool
	// FailPostWith, when set, answers every POST with this status.
	FailPostWith int
}

type blueprintFakeRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

func newBlueprintFakePort() *blueprintFakePort {
	return &blueprintFakePort{blueprints: map[string]map[string]any{}, Filler: true}
}

func (f *blueprintFakePort) Seed(blueprint map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	identifier, _ := blueprint["identifier"].(string)
	f.blueprints[identifier] = f.complete(blueprint)
}

func (f *blueprintFakePort) Take() []blueprintFakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	taken := f.Requests
	f.Requests = nil
	return taken
}

func (f *blueprintFakePort) Set(identifier, key string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blueprints[identifier][key] = value
}

func (f *blueprintFakePort) Get(identifier string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return blueprintDeepCopy(f.blueprints[identifier]).(map[string]any)
}

func blueprintDeepCopy(value any) any {
	raw, _ := json.Marshal(value)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (f *blueprintFakePort) complete(blueprint map[string]any) map[string]any {
	out := blueprintDeepCopy(blueprint).(map[string]any)
	out["createdAt"] = "2026-01-01T10:00:00.000Z"
	out["createdBy"] = "user-1"
	out["updatedAt"] = "2026-01-01T10:00:00.000Z"
	out["updatedBy"] = "user-1"
	if !f.Filler {
		return out
	}
	for _, key := range []string{"relations", "mirrorProperties", "calculationProperties", "aggregationProperties"} {
		if out[key] == nil {
			out[key] = map[string]any{}
		}
	}
	if relations, ok := out["relations"].(map[string]any); ok {
		for _, definition := range relations {
			if object, isObject := definition.(map[string]any); isObject {
				if _, set := object["required"]; !set {
					object["required"] = false
				}
				if _, set := object["many"]; !set {
					object["many"] = false
				}
			}
		}
	}
	if schema, ok := out["schema"].(map[string]any); ok && schema["required"] == nil {
		schema["required"] = []any{}
	}
	for _, key := range []string{"description", "icon", "ownership", "changelogDestination", "includeInGlobalSearch"} {
		if _, set := out[key]; !set {
			out[key] = nil
		}
	}
	return out
}

func blueprintMerge(target map[string]any, patch map[string]any) {
	for key, value := range patch {
		if value == nil {
			delete(target, key)
			continue
		}
		patchObject, patchIsObject := value.(map[string]any)
		targetObject, targetIsObject := target[key].(map[string]any)
		if patchIsObject && targetIsObject {
			blueprintMerge(targetObject, patchObject)
			continue
		}
		target[key] = value
	}
}

func (f *blueprintFakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	request := blueprintFakeRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &request.Body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Requests = append(f.Requests, request)

	respond := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	identifier := strings.TrimPrefix(r.URL.Path, "/v1/blueprints/")
	if r.URL.Path == "/v1/blueprints" {
		identifier = ""
	}
	switch {
	case r.Method == http.MethodPost && identifier == "":
		if f.FailPostWith != 0 {
			respond(f.FailPostWith, map[string]any{"ok": false, "error": "failure", "message": "boom"})
			return
		}
		id, _ := request.Body["identifier"].(string)
		if _, exists := f.blueprints[id]; exists {
			respond(http.StatusConflict, map[string]any{"ok": false, "error": "conflict", "message": "blueprint already exists"})
			return
		}
		f.blueprints[id] = f.complete(request.Body)
		respond(http.StatusCreated, map[string]any{"ok": true, "blueprint": f.blueprints[id]})
	case r.Method == http.MethodGet && identifier == "":
		list := []any{}
		for _, blueprint := range f.blueprints {
			list = append(list, blueprint)
		}
		respond(http.StatusOK, map[string]any{"ok": true, "blueprints": list})
	case r.Method == http.MethodGet:
		blueprint, ok := f.blueprints[identifier]
		if !ok {
			respond(http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "blueprint not found"})
			return
		}
		respond(http.StatusOK, map[string]any{"ok": true, "blueprint": blueprint})
	case r.Method == http.MethodPatch:
		blueprint, ok := f.blueprints[identifier]
		if !ok {
			respond(http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "blueprint not found"})
			return
		}
		blueprintMerge(blueprint, request.Body)
		blueprint["updatedAt"] = "2026-01-02T10:00:00.000Z"
		respond(http.StatusOK, map[string]any{"ok": true, "blueprint": blueprint})
	case r.Method == http.MethodDelete:
		if _, ok := f.blueprints[identifier]; !ok {
			respond(http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "blueprint not found"})
			return
		}
		delete(f.blueprints, identifier)
		respond(http.StatusOK, map[string]any{"ok": true})
	default:
		respond(http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method", "message": r.Method + " is not served"})
	}
}

// blueprintReviewEnvMu serialises the credential variables the provider reads in Configure. CodeBuild exports
// PORT_CLIENT_ID and PORT_CLIENT_SECRET, which conflict with the token these tests configure; t.Setenv cannot be
// used because the tests run in parallel.
var blueprintReviewEnvMu sync.Mutex

func blueprintReviewConfigure(server tfprotov6.ProviderServer, dv *tfprotov6.DynamicValue) (*tfprotov6.ConfigureProviderResponse, error) {
	blueprintReviewEnvMu.Lock()
	defer blueprintReviewEnvMu.Unlock()
	for _, name := range []string{"PORT_CLIENT_ID", "PORT_CLIENT_SECRET", "PORT_TOKEN", "PORT_BASE_URL"} {
		if value, ok := os.LookupEnv(name); ok {
			_ = os.Unsetenv(name)
			defer func(name, value string) { _ = os.Setenv(name, value) }(name, value)
		}
	}
	return server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{Config: dv})
}

// blueprintReviewServer starts the fake Port API and returns a configured provider server (no Terraform binary,
// no Port credentials).
func blueprintReviewServer(t *testing.T) (tfprotov6.ProviderServer, *blueprintFakePort) {
	t.Helper()
	fake := newBlueprintFakePort()
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)

	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	providerType := blueprintReviewSchemas(t, server).Provider.ValueType()
	cfg := blueprintReviewObject(providerType, map[string]tftypes.Value{
		"base_url": tftypes.NewValue(tftypes.String, api.URL),
		"token":    tftypes.NewValue(tftypes.String, "test-token"),
	})
	dv := blueprintReviewDynamic(t, providerType, cfg)
	resp, err := blueprintReviewConfigure(server, dv)
	if err != nil {
		t.Fatalf("ConfigureProvider: %v", err)
	}
	blueprintReviewNoErrors(t, "ConfigureProvider", resp.Diagnostics)
	return server, fake
}

func blueprintReviewSchemas(t *testing.T, server tfprotov6.ProviderServer) *tfprotov6.GetProviderSchemaResponse {
	t.Helper()
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	blueprintReviewNoErrors(t, "GetProviderSchema", resp.Diagnostics)
	return resp
}

func blueprintReviewResourceType(t *testing.T, server tfprotov6.ProviderServer) tftypes.Type {
	t.Helper()
	return blueprintReviewSchemas(t, server).ResourceSchemas["port_blueprint"].ValueType()
}

func blueprintReviewDataSourceType(t *testing.T, server tfprotov6.ProviderServer) tftypes.Type {
	t.Helper()
	return blueprintReviewSchemas(t, server).DataSourceSchemas["port_blueprint"].ValueType()
}

// blueprintReviewObject builds an object of the given type; attributes not listed are null.
func blueprintReviewObject(typ tftypes.Type, values map[string]tftypes.Value) tftypes.Value {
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

func blueprintReviewDynamic(t *testing.T, typ tftypes.Type, value tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

func blueprintReviewNoErrors(t *testing.T, call string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", call, d.Summary, d.Detail)
		}
	}
}

func blueprintReviewErrors(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return out
}

func blueprintReviewAttributes(t *testing.T, typ tftypes.Type, dv *tfprotov6.DynamicValue) map[string]tftypes.Value {
	t.Helper()
	if dv == nil {
		return nil
	}
	value, err := dv.Unmarshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	if value.IsNull() {
		return nil
	}
	attrs := map[string]tftypes.Value{}
	if err := value.As(&attrs); err != nil {
		t.Fatal(err)
	}
	return attrs
}

func blueprintReviewString(t *testing.T, attrs map[string]tftypes.Value, name string) (string, bool) {
	t.Helper()
	v := attrs[name]
	if v.IsNull() || !v.IsKnown() {
		return "", false
	}
	var s string
	if err := v.As(&s); err != nil {
		t.Fatalf("attribute %s: %v", name, err)
	}
	return s, true
}

func blueprintReviewString0(value string) tftypes.Value {
	return tftypes.NewValue(tftypes.String, value)
}

// blueprintReviewStep is the outcome of one real plan and apply.
type blueprintReviewStep struct {
	Planned map[string]tftypes.Value
	Applied map[string]tftypes.Value
	Private []byte
	// Identity is the identity the apply returned.
	Identity *tfprotov6.ResourceIdentityData
}

// blueprintReviewApply runs the real PlanResourceChange and ApplyResourceChange RPCs. With a prior state it plans
// an update, like Terraform: the proposed state is the configuration with the prior values of the computed attributes.
func blueprintReviewApply(t *testing.T, server tfprotov6.ProviderServer, prior map[string]tftypes.Value, priorPrivate []byte, config map[string]tftypes.Value) blueprintReviewStep {
	t.Helper()
	ctx := context.Background()
	typ := blueprintReviewResourceType(t, server)
	cfg := blueprintReviewObject(typ, config)

	priorValue := tftypes.NewValue(typ, nil)
	proposed := cfg
	if prior != nil {
		priorValue = blueprintReviewObject(typ, prior)
		merged := map[string]tftypes.Value{}
		for name, value := range config {
			merged[name] = value
		}
		for _, name := range []string{"created_at", "created_by", "updated_at", "updated_by"} {
			merged[name] = prior[name]
		}
		proposed = blueprintReviewObject(typ, merged)
	}

	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint",
		PriorState:       blueprintReviewDynamic(t, typ, priorValue),
		ProposedNewState: blueprintReviewDynamic(t, typ, proposed),
		Config:           blueprintReviewDynamic(t, typ, cfg),
		PriorPrivate:     priorPrivate,
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	blueprintReviewNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	apply, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "port_blueprint",
		PriorState:     blueprintReviewDynamic(t, typ, priorValue),
		PlannedState:   plan.PlannedState,
		Config:         blueprintReviewDynamic(t, typ, cfg),
		PlannedPrivate: plan.PlannedPrivate,
	})
	if err != nil {
		t.Fatalf("ApplyResourceChange: %v", err)
	}
	blueprintReviewNoErrors(t, "ApplyResourceChange", apply.Diagnostics)
	return blueprintReviewStep{
		Planned:  blueprintReviewAttributes(t, typ, plan.PlannedState),
		Applied:  blueprintReviewAttributes(t, typ, apply.NewState),
		Private:  apply.Private,
		Identity: apply.NewIdentity,
	}
}

func blueprintReviewRead(t *testing.T, server tfprotov6.ProviderServer, state map[string]tftypes.Value, private []byte, identity *tfprotov6.ResourceIdentityData) (map[string]tftypes.Value, *tfprotov6.ReadResourceResponse) {
	t.Helper()
	typ := blueprintReviewResourceType(t, server)
	resp, err := server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:        "port_blueprint",
		CurrentState:    blueprintReviewDynamic(t, typ, blueprintReviewObject(typ, state)),
		Private:         private,
		CurrentIdentity: identity,
	})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	blueprintReviewNoErrors(t, "ReadResource", resp.Diagnostics)
	return blueprintReviewAttributes(t, typ, resp.NewState), resp
}

func blueprintReviewImport(t *testing.T, server tfprotov6.ProviderServer, id string) (map[string]tftypes.Value, []byte) {
	t.Helper()
	ctx := context.Background()
	typ := blueprintReviewResourceType(t, server)
	imported, err := server.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{TypeName: "port_blueprint", ID: id})
	if err != nil {
		t.Fatalf("ImportResourceState: %v", err)
	}
	blueprintReviewNoErrors(t, "ImportResourceState", imported.Diagnostics)
	if len(imported.ImportedResources) != 1 {
		t.Fatalf("imported %d resources, want 1", len(imported.ImportedResources))
	}
	res := imported.ImportedResources[0]
	read, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName:        "port_blueprint",
		CurrentState:    res.State,
		Private:         res.Private,
		CurrentIdentity: res.Identity,
	})
	if err != nil {
		t.Fatalf("ReadResource after import: %v", err)
	}
	blueprintReviewNoErrors(t, "ReadResource after import", read.Diagnostics)
	return blueprintReviewAttributes(t, typ, read.NewState), read.Private
}

// blueprintReviewJSON compares two JSON strings by value.
func blueprintReviewJSON(a, b string) bool {
	var left, right any
	if json.Unmarshal([]byte(a), &left) != nil || json.Unmarshal([]byte(b), &right) != nil {
		return false
	}
	l, _ := json.Marshal(left)
	r, _ := json.Marshal(right)
	return string(l) == string(r)
}

// blueprintReviewEqualStates compares two states attribute by attribute; JSON documents by value.
func blueprintReviewEqualStates(t *testing.T, label string, want, got map[string]tftypes.Value) {
	t.Helper()
	for name, w := range want {
		switch name {
		case "schema", "relations", "mirror_properties", "calculation_properties", "ownership", "changelog_destination":
			wantJSON, wantOK := blueprintReviewString(t, want, name)
			gotJSON, gotOK := blueprintReviewString(t, got, name)
			if wantOK != gotOK || (wantOK && !blueprintReviewJSON(wantJSON, gotJSON)) {
				t.Errorf("%s: attribute %q = %s, want %s", label, name, got[name], w)
			}
		default:
			if !w.Equal(got[name]) {
				t.Errorf("%s: attribute %q = %s, want %s", label, name, got[name], w)
			}
		}
	}
}
