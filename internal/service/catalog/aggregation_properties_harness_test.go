// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"encoding/json"
	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const aggReviewBlueprint = "svc"

// aggReviewRequest is one request the provider sent to the fake Port API.
type aggReviewRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// aggFakeFailure makes the next Times PATCH (or GET) requests fail with Status. With Apply set, a PATCH is
// applied before it answers, as Port does when it stores a write and still answers 5xx.
type aggFakeFailure struct {
	Status  int
	Message string
	Apply   bool
	Times   int
}

// aggFake is a small stateful Port: one blueprint whose aggregationProperties map merges on PATCH the way the
// live API does (maps by key, nested objects by field, null removes a key; contract Q1-Q4). With replace set,
// a PATCH replaces a key's whole object instead, to show the provider does not depend on the merge. It fills
// what Port fills on its own: type, and measureTimeBy for an average that has none. PUT, DELETE and POST on a
// blueprint are refused with 405 and recorded as forbidden.
type aggFake struct {
	mu        sync.Mutex
	exists    bool
	replace   bool
	props     map[string]map[string]any
	requests  []aggReviewRequest
	forbidden []string
	patchFail *aggFakeFailure
	getFail   *aggFakeFailure
}

func newAggFake() *aggFake {
	return &aggFake{exists: true, props: map[string]map[string]any{}}
}

func (f *aggFake) seed(key string, object map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.props[key] = object
}

func (f *aggFake) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.props[key]
	return ok
}

func (f *aggFake) stored(key string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.props[key]
}

func (f *aggFake) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.props))
	for key := range f.props {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func (f *aggFake) recorded() []aggReviewRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]aggReviewRequest(nil), f.requests...)
}

func (f *aggFake) patches() []aggReviewRequest {
	var out []aggReviewRequest
	for _, request := range f.recorded() {
		if request.Method == http.MethodPatch {
			out = append(out, request)
		}
	}
	return out
}

func aggDeepMerge(dst, src map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range dst {
		out[k] = v
	}
	for k, v := range src {
		srcMap, srcIsMap := v.(map[string]any)
		dstMap, dstIsMap := out[k].(map[string]any)
		if srcIsMap && dstIsMap {
			out[k] = aggDeepMerge(dstMap, srcMap)
			continue
		}
		out[k] = v
	}
	return out
}

func (f *aggFake) apply(body map[string]any) {
	properties, _ := body["aggregationProperties"].(map[string]any)
	for key, value := range properties {
		object, isObject := value.(map[string]any)
		if !isObject {
			delete(f.props, key)
			continue
		}
		merged := aggDeepMerge(f.props[key], object)
		if f.replace {
			merged = object
		}
		if spec, ok := merged["calculationSpec"].(map[string]any); ok && spec["func"] == "average" {
			if _, set := spec["measureTimeBy"]; !set {
				spec["measureTimeBy"] = "$createdAt"
			}
		}
		f.props[key] = merged
	}
}

func (f *aggFake) render() map[string]any {
	properties := map[string]any{}
	for key, stored := range f.props {
		out := map[string]any{"type": "number"}
		for k, v := range stored {
			out[k] = v
		}
		properties[key] = out
	}
	return map[string]any{"ok": true, "blueprint": map[string]any{
		"identifier":            aggReviewBlueprint,
		"title":                 "Service",
		"schema":                map[string]any{"properties": map[string]any{}, "required": []any{}},
		"mirrorProperties":      map[string]any{},
		"calculationProperties": map[string]any{},
		"aggregationProperties": properties,
		"relations":             map[string]any{},
	}}
}

func (f *aggFake) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	entry := aggReviewRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &entry.Body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, entry)

	if r.URL.Path != "/v1/blueprints/"+aggReviewBlueprint || !f.exists {
		aggFakeError(w, http.StatusNotFound, "Blueprint was not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if f.getFail != nil && f.getFail.Times > 0 {
			f.getFail.Times--
			aggFakeError(w, f.getFail.Status, f.getFail.Message)
			return
		}
	case http.MethodPatch:
		if f.patchFail != nil && f.patchFail.Times > 0 {
			f.patchFail.Times--
			if f.patchFail.Apply {
				f.apply(entry.Body)
			}
			aggFakeError(w, f.patchFail.Status, f.patchFail.Message)
			return
		}
		f.apply(entry.Body)
	default:
		f.forbidden = append(f.forbidden, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = json.NewEncoder(w).Encode(f.render())
}

func aggFakeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("X-Trace-Id", "trace-123")
	w.WriteHeader(status)
	body, _ := json.Marshal(map[string]any{"ok": false, "error": "failed", "message": message})
	_, _ = w.Write(body)
}

// aggReviewServer starts the fake Port and returns a configured provider server (no Terraform binary, no Port
// credentials). Ambient credentials are cleared first.
func aggReviewServer(t *testing.T, fake *aggFake) tfprotov6.ProviderServer {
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
	providerType := aggReviewSchemaResponse(t, server).Provider.ValueType()
	cfg := aggObject(providerType.(tftypes.Object), map[string]tftypes.Value{
		"base_url": tftypes.NewValue(tftypes.String, api.URL),
		"token":    tftypes.NewValue(tftypes.String, "test-token"),
	})
	resp, err := server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{
		Config: aggDynamic(t, providerType, cfg),
	})
	if err != nil {
		t.Fatalf("ConfigureProvider: %v", err)
	}
	aggNoErrors(t, "ConfigureProvider", resp.Diagnostics)
	return server
}

func aggReviewSchemaResponse(t *testing.T, server tfprotov6.ProviderServer) *tfprotov6.GetProviderSchemaResponse {
	t.Helper()
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	aggNoErrors(t, "GetProviderSchema", resp.Diagnostics)
	return resp
}

// aggTypes holds the tftypes of the resource, so tests can build configurations without repeating nulls.
type aggTypes struct {
	resource            tftypes.Object
	property            tftypes.Object
	method              tftypes.Object
	countDistinct       tftypes.Object
	averageEntities     tftypes.Object
	averageByProperty   tftypes.Object
	aggregateByProperty tftypes.Object
	pathFilter          tftypes.Object
	dataSource          tftypes.Object
}

func aggReviewTypes(t *testing.T, server tfprotov6.ProviderServer) aggTypes {
	t.Helper()
	schemas := aggReviewSchemaResponse(t, server)
	resource := schemas.ResourceSchemas["port_aggregation_properties"].ValueType().(tftypes.Object)
	property := resource.AttributeTypes["properties"].(tftypes.Map).ElementType.(tftypes.Object)
	method := property.AttributeTypes["method"].(tftypes.Object)
	return aggTypes{
		resource:            resource,
		property:            property,
		method:              method,
		countDistinct:       method.AttributeTypes["count_distinct"].(tftypes.Object),
		averageEntities:     method.AttributeTypes["average_entities"].(tftypes.Object),
		averageByProperty:   method.AttributeTypes["average_by_property"].(tftypes.Object),
		aggregateByProperty: method.AttributeTypes["aggregate_by_property"].(tftypes.Object),
		pathFilter:          property.AttributeTypes["path_filter"].(tftypes.List).ElementType.(tftypes.Object),
		dataSource:          schemas.DataSourceSchemas["port_aggregation_properties"].ValueType().(tftypes.Object),
	}
}

// aggObject builds an object of the given type; attributes not listed are null.
func aggObject(typ tftypes.Object, values map[string]tftypes.Value) tftypes.Value {
	full := make(map[string]tftypes.Value, len(typ.AttributeTypes))
	for name, attrType := range typ.AttributeTypes {
		if v, ok := values[name]; ok {
			full[name] = v
			continue
		}
		full[name] = tftypes.NewValue(attrType, nil)
	}
	return tftypes.NewValue(typ, full)
}

func aggDynamic(t *testing.T, typ tftypes.Type, value tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

func aggNoErrors(t *testing.T, call string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s: %s", call, d.Summary, d.Detail)
		}
	}
}

func aggErrors(diags []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(out, "\n")
}

func aggWarnings(diags []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityWarning {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(out, "\n")
}

func aggAttributes(t *testing.T, typ tftypes.Type, dv *tfprotov6.DynamicValue) map[string]tftypes.Value {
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

// aggStep returns the child of an object or map value, or a null of unknown type when it is absent.
func aggStep(value tftypes.Value, steps ...string) tftypes.Value {
	for _, step := range steps {
		if value.IsNull() || !value.IsKnown() {
			return tftypes.NewValue(tftypes.String, nil)
		}
		children := map[string]tftypes.Value{}
		if err := value.As(&children); err != nil {
			return tftypes.NewValue(tftypes.String, nil)
		}
		child, ok := children[step]
		if !ok {
			return tftypes.NewValue(tftypes.String, nil)
		}
		value = child
	}
	return value
}

func aggString(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
func aggBool(v bool) tftypes.Value     { return tftypes.NewValue(tftypes.Bool, v) }

// ---- configuration builders ----

func (ts aggTypes) countEntities() tftypes.Value {
	return aggObject(ts.method, map[string]tftypes.Value{"count_entities": aggBool(true)})
}

func (ts aggTypes) countDistinctMethod(property string) tftypes.Value {
	return aggObject(ts.method, map[string]tftypes.Value{
		"count_distinct": aggObject(ts.countDistinct, map[string]tftypes.Value{"property": aggString(property)}),
	})
}

// averageEntitiesMethod sets measure_time_by only when it is not empty.
func (ts aggTypes) averageEntitiesMethod(averageOf, measure string) tftypes.Value {
	values := map[string]tftypes.Value{"average_of": aggString(averageOf)}
	if measure != "" {
		values["measure_time_by"] = aggString(measure)
	}
	return aggObject(ts.method, map[string]tftypes.Value{"average_entities": aggObject(ts.averageEntities, values)})
}

func (ts aggTypes) averageByPropertyMethod(property, averageOf, measure string) tftypes.Value {
	values := map[string]tftypes.Value{"property": aggString(property), "average_of": aggString(averageOf)}
	if measure != "" {
		values["measure_time_by"] = aggString(measure)
	}
	return aggObject(ts.method, map[string]tftypes.Value{"average_by_property": aggObject(ts.averageByProperty, values)})
}

func (ts aggTypes) aggregateMethod(function, property string) tftypes.Value {
	return aggObject(ts.method, map[string]tftypes.Value{
		"aggregate_by_property": aggObject(ts.aggregateByProperty, map[string]tftypes.Value{"func": aggString(function), "property": aggString(property)}),
	})
}

// prop builds one element of properties; extra sets icon, description, query and path_filter.
func (ts aggTypes) prop(title, target string, method tftypes.Value, extra map[string]tftypes.Value) tftypes.Value {
	values := map[string]tftypes.Value{"title": aggString(title), "target": aggString(target), "method": method}
	for k, v := range extra {
		values[k] = v
	}
	return aggObject(ts.property, values)
}

func (ts aggTypes) pathFilterValue(from string, path ...string) tftypes.Value {
	elements := make([]tftypes.Value, 0, len(path))
	for _, step := range path {
		elements = append(elements, aggString(step))
	}
	values := map[string]tftypes.Value{"path": tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elements)}
	if from != "" {
		values["from_blueprint"] = aggString(from)
	}
	return tftypes.NewValue(tftypes.List{ElementType: ts.pathFilter}, []tftypes.Value{aggObject(ts.pathFilter, values)})
}

// config builds the resource configuration: the blueprint, the keys, and extra top-level attributes (force).
func (ts aggTypes) config(properties map[string]tftypes.Value, extra map[string]tftypes.Value) map[string]tftypes.Value {
	out := map[string]tftypes.Value{
		"blueprint":  aggString(aggReviewBlueprint),
		"properties": tftypes.NewValue(tftypes.Map{ElementType: ts.property}, properties),
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// ---- protocol driver ----

// aggState is one resource instance as the RPCs carry it.
type aggState struct {
	Attributes map[string]tftypes.Value
	Value      tftypes.Value
	Private    []byte
	Identity   *tfprotov6.ResourceIdentityData
}

// aggProposed mimics Terraform's proposed new state: the configuration, with the prior value kept for a
// Computed attribute the configuration leaves null (measure_time_by of a key that exists in the prior state).
func (ts aggTypes) proposed(prior tftypes.Value, config map[string]tftypes.Value) tftypes.Value {
	merged := map[string]tftypes.Value{}
	for k, v := range config {
		merged[k] = v
	}
	if !prior.IsNull() {
		priorProperties := aggStep(prior, "properties")
		var configured map[string]tftypes.Value
		if err := config["properties"].As(&configured); err == nil {
			rebuilt := map[string]tftypes.Value{}
			for key, element := range configured {
				rebuilt[key] = ts.keepMeasure(element, aggStep(priorProperties, key))
			}
			merged["properties"] = tftypes.NewValue(tftypes.Map{ElementType: ts.property}, rebuilt)
		}
	}
	return aggObject(ts.resource, merged)
}

func (ts aggTypes) keepMeasure(element, prior tftypes.Value) tftypes.Value {
	if prior.IsNull() {
		return element
	}
	var elementAttrs map[string]tftypes.Value
	if err := element.As(&elementAttrs); err != nil {
		return element
	}
	elementAttrs = aggCopy(elementAttrs) // As returns the value's own map: copy before changing it
	var methodAttrs map[string]tftypes.Value
	if err := elementAttrs["method"].As(&methodAttrs); err != nil {
		return element
	}
	methodAttrs = aggCopy(methodAttrs)
	for _, variant := range []string{"average_entities", "average_by_property"} {
		configured := methodAttrs[variant]
		if configured.IsNull() {
			continue
		}
		var variantAttrs map[string]tftypes.Value
		if err := configured.As(&variantAttrs); err != nil || !variantAttrs["measure_time_by"].IsNull() {
			continue
		}
		variantAttrs = aggCopy(variantAttrs)
		priorMeasure := aggStep(prior, "method", variant, "measure_time_by")
		if priorMeasure.IsNull() {
			continue
		}
		variantAttrs["measure_time_by"] = priorMeasure
		methodAttrs[variant] = tftypes.NewValue(configured.Type(), variantAttrs)
	}
	elementAttrs["method"] = tftypes.NewValue(elementAttrs["method"].Type(), methodAttrs)
	return tftypes.NewValue(element.Type(), elementAttrs)
}

// aggPlan runs the real PlanResourceChange.
func aggPlan(t *testing.T, ts aggTypes, server tfprotov6.ProviderServer, prior *aggState, config map[string]tftypes.Value) *tfprotov6.PlanResourceChangeResponse {
	t.Helper()
	typ := ts.resource
	null := tftypes.NewValue(typ, nil)
	priorValue, priorPrivate := null, []byte(nil)
	var priorIdentity *tfprotov6.ResourceIdentityData
	if prior != nil {
		priorValue, priorPrivate, priorIdentity = prior.Value, prior.Private, prior.Identity
	}
	cfg, proposed := null, null
	if config != nil {
		cfg = aggObject(typ, config)
		proposed = ts.proposed(priorValue, config)
	}
	plan, err := server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "port_aggregation_properties",
		PriorState:       aggDynamic(t, typ, priorValue),
		ProposedNewState: aggDynamic(t, typ, proposed),
		Config:           aggDynamic(t, typ, cfg),
		PriorPrivate:     priorPrivate,
		PriorIdentity:    priorIdentity,
	})
	if err != nil {
		t.Fatalf("PlanResourceChange: %v", err)
	}
	return plan
}

// aggApply runs the real PlanResourceChange and ApplyResourceChange for a create (prior is nil), an update
// (prior and config set) or a destroy (config nil). It returns the planned attributes, the new state and the
// apply diagnostics.
func aggApply(t *testing.T, ts aggTypes, server tfprotov6.ProviderServer, prior *aggState, config map[string]tftypes.Value) (planned map[string]tftypes.Value, applied *aggState, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	typ := ts.resource
	null := tftypes.NewValue(typ, nil)
	priorValue := null
	var priorIdentity *tfprotov6.ResourceIdentityData
	if prior != nil {
		priorValue, priorIdentity = prior.Value, prior.Identity
	}
	cfg := null
	if config != nil {
		cfg = aggObject(typ, config)
	}
	plan := aggPlan(t, ts, server, prior, config)
	aggNoErrors(t, "PlanResourceChange", plan.Diagnostics)

	apply, err := server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:        "port_aggregation_properties",
		PriorState:      aggDynamic(t, typ, priorValue),
		PlannedState:    plan.PlannedState,
		Config:          aggDynamic(t, typ, cfg),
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
	return aggAttributes(t, typ, plan.PlannedState), &aggState{
		Attributes: aggAttributes(t, typ, apply.NewState),
		Value:      newValue,
		Private:    apply.Private,
		Identity:   apply.NewIdentity,
	}, apply.Diagnostics
}

func aggMustApply(t *testing.T, ts aggTypes, server tfprotov6.ProviderServer, prior *aggState, config map[string]tftypes.Value) (map[string]tftypes.Value, *aggState) {
	t.Helper()
	planned, applied, diags := aggApply(t, ts, server, prior, config)
	aggNoErrors(t, "ApplyResourceChange", diags)
	return planned, applied
}

func aggRead(t *testing.T, ts aggTypes, server tfprotov6.ProviderServer, state *aggState) (*aggState, []*tfprotov6.Diagnostic) {
	t.Helper()
	resp, err := server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:        "port_aggregation_properties",
		CurrentState:    aggDynamic(t, ts.resource, state.Value),
		Private:         state.Private,
		CurrentIdentity: state.Identity,
	})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	value, err := resp.NewState.Unmarshal(ts.resource)
	if err != nil {
		t.Fatal(err)
	}
	return &aggState{
		Attributes: aggAttributes(t, ts.resource, resp.NewState),
		Value:      value,
		Private:    resp.Private,
		Identity:   resp.NewIdentity,
	}, resp.Diagnostics
}

func aggImport(t *testing.T, ts aggTypes, server tfprotov6.ProviderServer, id string) (*aggState, []*tfprotov6.Diagnostic) {
	t.Helper()
	imported, err := server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_aggregation_properties",
		ID:       id,
	})
	if err != nil {
		t.Fatalf("ImportResourceState: %v", err)
	}
	if len(imported.ImportedResources) != 1 {
		return nil, imported.Diagnostics
	}
	res := imported.ImportedResources[0]
	value, err := res.State.Unmarshal(ts.resource)
	if err != nil {
		t.Fatal(err)
	}
	return &aggState{
		Attributes: aggAttributes(t, ts.resource, res.State),
		Value:      value,
		Private:    res.Private,
		Identity:   res.Identity,
	}, imported.Diagnostics
}

// aggOwned decodes the owned keys from the private state bytes of an RPC response; ok is false without a record.
func aggOwned(t *testing.T, private []byte) (keys []string, ok bool) {
	t.Helper()
	if len(private) == 0 {
		return nil, false
	}
	var entries map[string][]byte
	if err := json.Unmarshal(private, &entries); err != nil {
		t.Fatalf("private state %s: %v", private, err)
	}
	raw, found := entries[aggregationPropertiesOwnedKey]
	if !found {
		return nil, false
	}
	var record aggregationPropertiesOwnedRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatalf("owned record %s: %v", raw, err)
	}
	return record.Keys, true
}

func aggCopy(in map[string]tftypes.Value) map[string]tftypes.Value {
	out := make(map[string]tftypes.Value, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
