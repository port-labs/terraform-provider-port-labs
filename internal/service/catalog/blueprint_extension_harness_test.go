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

const extensionTestBlueprintID = "extension-fixture"

type extensionRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// extensionFakePort is the one small httptest handler of the unit tests and probes: it serves a blueprint, applies
// Port's documented PATCH merge ({key: null} removes) and records every request. It stands in for no acceptance test.
type extensionFakePort struct {
	mu         sync.Mutex
	blueprint  map[string]any
	structure  map[string]any
	missing    bool
	requests   []extensionRecordedRequest
	rateLimit  int
	afterPatch func(blueprint map[string]any)
	// mergeArrays makes PATCH merge arrays by index, as Port does for schema.required.
	mergeArrays bool
}

func newExtensionFakePort(blueprint map[string]any) *extensionFakePort {
	return &extensionFakePort{blueprint: blueprint}
}

func extensionMerge(dst, patch map[string]any, mergeArrays bool) {
	for k, v := range patch {
		switch pv := v.(type) {
		case nil:
			delete(dst, k)
		case map[string]any:
			if dm, ok := dst[k].(map[string]any); ok {
				extensionMerge(dm, pv, mergeArrays)
			} else {
				clean := map[string]any{}
				extensionMerge(clean, pv, mergeArrays)
				dst[k] = clean
			}
		case []any:
			if da, ok := dst[k].([]any); ok && mergeArrays {
				for i, e := range pv {
					if i < len(da) {
						da[i] = e
					} else {
						da = append(da, e)
					}
				}
				dst[k] = da
			} else {
				dst[k] = v
			}
		default:
			dst[k] = v
		}
	}
}

func (f *extensionFakePort) recorded() []extensionRecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]extensionRecordedRequest{}, f.requests...)
}

func (f *extensionFakePort) patches() []extensionRecordedRequest {
	var out []extensionRecordedRequest
	for _, r := range f.recorded() {
		if r.Method == http.MethodPatch {
			out = append(out, r)
		}
	}
	return out
}

func (f *extensionFakePort) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	f.requests = append(f.requests, extensionRecordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})

	if f.rateLimit > 0 {
		f.rateLimit--
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	write := func(status int, payload any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}
	notFound := func() {
		write(http.StatusNotFound, map[string]any{"ok": false, "error": "not_found", "message": "not found"})
	}

	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/structure"):
		if f.missing || f.structure == nil {
			notFound()
			return
		}
		write(http.StatusOK, map[string]any{"ok": true, "blueprint": f.structure})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/blueprints/"+extensionTestBlueprintID:
		if f.missing {
			notFound()
			return
		}
		write(http.StatusOK, map[string]any{"ok": true, "blueprint": f.blueprint})
	case r.Method == http.MethodPatch && r.URL.Path == "/v1/blueprints/"+extensionTestBlueprintID:
		if f.missing {
			notFound()
			return
		}
		if schemaBody, ok := body["schema"].(map[string]any); ok {
			if v, present := schemaBody["required"]; present && v == nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_request", "message": "\"schema/required\" must be array"})
				return
			}
		}
		extensionMerge(f.blueprint, body, f.mergeArrays)
		if f.afterPatch != nil {
			f.afterPatch(f.blueprint)
		}
		write(http.StatusOK, map[string]any{"ok": true, "blueprint": f.blueprint})
	default:
		write(http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "unexpected", "message": r.Method + " " + r.URL.Path})
	}
}

func extensionFixtureBlueprint() map[string]any {
	return map[string]any{
		"identifier": extensionTestBlueprintID,
		"title":      "Fixture",
		"schema":     map[string]any{"properties": map[string]any{}, "required": []any{}},
		"relations":  map[string]any{}, "mirrorProperties": map[string]any{},
		"calculationProperties": map[string]any{}, "aggregationProperties": map[string]any{},
	}
}

// extensionHarness drives the provider through the Terraform protocol, so private state, identity and semantic
// equality behave exactly as in a real run.
type extensionHarness struct {
	t        *testing.T
	fake     *extensionFakePort
	server   tfprotov6.ProviderServer
	resType  tftypes.Object
	dsType   tftypes.Object
	identity tftypes.Object
}

func newExtensionHarness(t *testing.T, fake *extensionFakePort) *extensionHarness {
	t.Helper()
	t.Setenv("PORT_CLIENT_ID", "")
	t.Setenv("PORT_CLIENT_SECRET", "")
	t.Setenv("PORT_TOKEN", "")
	t.Setenv("PORT_BASE_URL", "")
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	ctx := context.Background()
	server, err := providerserver.NewProtocol6WithError(framework.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	h := &extensionHarness{
		t: t, fake: fake, server: server,
		resType:  schemas.ResourceSchemas["port_blueprint_extension"].ValueType().(tftypes.Object),
		dsType:   schemas.DataSourceSchemas["port_blueprint_extension"].ValueType().(tftypes.Object),
		identity: tftypes.Object{AttributeTypes: map[string]tftypes.Type{"identifier": tftypes.String}},
	}

	providerType := schemas.Provider.ValueType().(tftypes.Object)
	cfg := extensionObject(providerType, map[string]tftypes.Value{
		"base_url": tftypes.NewValue(tftypes.String, srv.URL),
		"token":    tftypes.NewValue(tftypes.String, "static-token"),
	})
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: extensionDynamic(t, providerType, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	extensionNoErrors(t, configured.Diagnostics)
	return h
}

func extensionDynamic(t *testing.T, typ tftypes.Type, v tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

// extensionObject builds an object value; attributes not given are null.
func extensionObject(typ tftypes.Object, attrs map[string]tftypes.Value) tftypes.Value {
	values := map[string]tftypes.Value{}
	for name, attrType := range typ.AttributeTypes {
		if v, ok := attrs[name]; ok {
			values[name] = v
		} else {
			values[name] = tftypes.NewValue(attrType, nil)
		}
	}
	return tftypes.NewValue(typ, values)
}

func extensionString(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

func extensionBool(b bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, b) }

func extensionStringSet(names ...string) tftypes.Value {
	values := make([]tftypes.Value, 0, len(names))
	for _, n := range names {
		values = append(values, extensionString(n))
	}
	return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, values)
}

func extensionJSON(t *testing.T, v any) tftypes.Value {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return extensionString(string(raw))
}

func extensionNoErrors(t *testing.T, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("unexpected error diagnostic: %s: %s", d.Summary, d.Detail)
		}
	}
}

func extensionErrors(diags []*tfprotov6.Diagnostic) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d)
		}
	}
	return out
}

func extensionHasDiagnostic(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, contains string) bool {
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.Summary+" "+d.Detail, contains) {
			return true
		}
	}
	return false
}

func (h *extensionHarness) null() tftypes.Value { return tftypes.NewValue(h.resType, nil) }

func (h *extensionHarness) identityOf(state tftypes.Value) *tfprotov6.ResourceIdentityData {
	h.t.Helper()
	if state.IsNull() {
		return nil
	}
	attrs := map[string]tftypes.Value{}
	if err := state.As(&attrs); err != nil {
		h.t.Fatal(err)
	}
	id := tftypes.NewValue(h.identity, map[string]tftypes.Value{"identifier": attrs["identifier"]})
	return &tfprotov6.ResourceIdentityData{IdentityData: extensionDynamic(h.t, h.identity, id)}
}

func (h *extensionHarness) validate(cfg tftypes.Value) []*tfprotov6.Diagnostic {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "port_blueprint_extension",
		Config:   extensionDynamic(h.t, h.resType, cfg),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.Diagnostics
}

type extensionPlanResult struct {
	planned tftypes.Value
	private []byte
	diags   []*tfprotov6.Diagnostic
}

// plan runs PlanResourceChange; no attribute is computed, so the proposed state is the configuration.
func (h *extensionHarness) plan(prior, cfg tftypes.Value, priorPrivate []byte) extensionPlanResult {
	h.t.Helper()
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_blueprint_extension",
		PriorState:       extensionDynamic(h.t, h.resType, prior),
		ProposedNewState: extensionDynamic(h.t, h.resType, cfg),
		Config:           extensionDynamic(h.t, h.resType, cfg),
		PriorPrivate:     priorPrivate,
		PriorIdentity:    h.identityOf(prior),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	out := extensionPlanResult{private: resp.PlannedPrivate, diags: resp.Diagnostics}
	if resp.PlannedState != nil {
		v, err := resp.PlannedState.Unmarshal(h.resType)
		if err != nil {
			h.t.Fatal(err)
		}
		out.planned = v
	}
	return out
}

type extensionApplyResult struct {
	state   tftypes.Value
	private []byte
	diags   []*tfprotov6.Diagnostic
}

func (h *extensionHarness) apply(prior, cfg tftypes.Value, planned extensionPlanResult) extensionApplyResult {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:        "port_blueprint_extension",
		PriorState:      extensionDynamic(h.t, h.resType, prior),
		PlannedState:    extensionDynamic(h.t, h.resType, planned.planned),
		Config:          extensionDynamic(h.t, h.resType, cfg),
		PlannedPrivate:  planned.private,
		PlannedIdentity: h.identityOf(planned.planned),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	out := extensionApplyResult{private: resp.Private, diags: resp.Diagnostics}
	if resp.NewState != nil {
		v, err := resp.NewState.Unmarshal(h.resType)
		if err != nil {
			h.t.Fatal(err)
		}
		out.state = v
	}
	return out
}

// planAndApply plans and applies a configuration against the prior state and private data.
func (h *extensionHarness) planAndApply(prior, cfg tftypes.Value, priorPrivate []byte) extensionApplyResult {
	h.t.Helper()
	planned := h.plan(prior, cfg, priorPrivate)
	extensionNoErrors(h.t, planned.diags)
	applied := h.apply(prior, cfg, planned)
	extensionNoErrors(h.t, applied.diags)
	if !applied.state.Equal(planned.planned) {
		h.t.Fatalf("provider produced inconsistent result after apply:\nplanned=%v\nnew    =%v", planned.planned, applied.state)
	}
	return applied
}

type extensionReadResult struct {
	state    tftypes.Value
	private  []byte
	identity tftypes.Value
	diags    []*tfprotov6.Diagnostic
}

func (h *extensionHarness) read(state tftypes.Value, private []byte) extensionReadResult {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:        "port_blueprint_extension",
		CurrentState:    extensionDynamic(h.t, h.resType, state),
		Private:         private,
		CurrentIdentity: h.identityOf(state),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	out := extensionReadResult{private: resp.Private, diags: resp.Diagnostics}
	if resp.NewState != nil {
		v, err := resp.NewState.Unmarshal(h.resType)
		if err != nil {
			h.t.Fatal(err)
		}
		out.state = v
	}
	if resp.NewIdentity != nil && resp.NewIdentity.IdentityData != nil {
		v, err := resp.NewIdentity.IdentityData.Unmarshal(h.identity)
		if err != nil {
			h.t.Fatal(err)
		}
		out.identity = v
	}
	return out
}

// importThenRead imports by ID and runs the Read Terraform issues right after.
func (h *extensionHarness) importThenRead(id string) extensionReadResult {
	h.t.Helper()
	imported, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_blueprint_extension",
		ID:       id,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	extensionNoErrors(h.t, imported.Diagnostics)
	if len(imported.ImportedResources) != 1 {
		h.t.Fatalf("expected one imported resource, got %d", len(imported.ImportedResources))
	}
	state, err := imported.ImportedResources[0].State.Unmarshal(h.resType)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.read(state, imported.ImportedResources[0].Private)
}

func extensionAttrs(t *testing.T, v tftypes.Value) map[string]tftypes.Value {
	t.Helper()
	attrs := map[string]tftypes.Value{}
	if err := v.As(&attrs); err != nil {
		t.Fatal(err)
	}
	return attrs
}

// extensionAttrString returns the string value of an attribute, or "" with ok false when it is null.
func extensionAttrString(t *testing.T, v tftypes.Value, name string) (string, bool) {
	t.Helper()
	attr := extensionAttrs(t, v)[name]
	if attr.IsNull() {
		return "", false
	}
	var s string
	if err := attr.As(&s); err != nil {
		t.Fatal(err)
	}
	return s, true
}

func extensionAttrJSON(t *testing.T, v tftypes.Value, name string) map[string]any {
	t.Helper()
	s, ok := extensionAttrString(t, v, name)
	if !ok {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("attribute %s is not JSON: %v (%s)", name, err, s)
	}
	return out
}

// extensionConfig builds a resource configuration for the fixture blueprint; unset attributes are null.
func (h *extensionHarness) config(attrs map[string]tftypes.Value) tftypes.Value {
	merged := map[string]tftypes.Value{"identifier": extensionString(extensionTestBlueprintID)}
	for k, v := range attrs {
		merged[k] = v
	}
	return extensionObject(h.resType, merged)
}
