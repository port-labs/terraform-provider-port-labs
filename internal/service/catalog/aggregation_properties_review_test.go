// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The probes below run the real provider server (Plan, Apply, Read, Import, Validate) against the fake Port.
// They assert the quality-bar rules (C6 parity, C9 PATCH only, C19 ownership), not the requests the code
// happens to send. They never skip and need neither credentials nor a Terraform binary.

func aggFailOnForbidden(t *testing.T, fake *aggFake) {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.forbidden) > 0 {
		t.Errorf("forbidden requests reached Port: %v (only GET and PATCH of a blueprint are allowed, C9)", fake.forbidden)
	}
}

func aggPatchedKeys(request aggReviewRequest) []string {
	properties, _ := request.Body["aggregationProperties"].(map[string]any)
	keys := make([]string, 0, len(properties))
	for key := range properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// TestReviewAggregationProperties_MinimalConfig: a one-key count_entities configuration validates, and so does
// one configuration per method, without an ExactlyOneOf error. A key without title is rejected at the title.
func TestReviewAggregationProperties_MinimalConfig(t *testing.T) {
	ctx := context.Background()
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	validate := func(config map[string]tftypes.Value) []*tfprotov6.Diagnostic {
		t.Helper()
		resp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
			TypeName: "port_aggregation_properties",
			Config:   aggDynamic(t, ts.resource, aggObject(ts.resource, config)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Diagnostics
	}

	methods := map[string]tftypes.Value{
		"count_entities":        ts.countEntities(),
		"count_distinct":        ts.countDistinctMethod("size"),
		"average_entities":      ts.averageEntitiesMethod("day", ""),
		"average_by_property":   ts.averageByPropertyMethod("size", "week", "$createdAt"),
		"aggregate_by_property": ts.aggregateMethod("median", "size"),
	}
	for name, method := range methods {
		t.Run(name, func(t *testing.T) {
			diags := validate(ts.config(map[string]tftypes.Value{"total": ts.prop("Total", "child", method, nil)}, nil))
			if errs := aggErrors(diags); errs != "" {
				t.Fatalf("a one-variant configuration must validate, got: %s", errs)
			}
		})
	}

	noTitle := aggObject(ts.property, map[string]tftypes.Value{"target": aggString("child"), "method": ts.countEntities()})
	errs := aggErrors(validate(ts.config(map[string]tftypes.Value{"total": noTitle}, nil)))
	if !strings.Contains(errs, "title") {
		t.Fatalf("a key without title must be rejected at title, got %q", errs)
	}

	// The data source needs only the blueprint.
	dsType := ts.dataSource
	dsConfig := aggDynamic(t, dsType, aggObject(dsType, map[string]tftypes.Value{"blueprint": aggString(aggReviewBlueprint)}))
	dsValidate, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "port_aggregation_properties", Config: dsConfig})
	if err != nil {
		t.Fatal(err)
	}
	aggNoErrors(t, "ValidateDataResourceConfig", dsValidate.Diagnostics)

	// A minimal configuration plans and applies, and the second plan is empty.
	config := ts.config(map[string]tftypes.Value{"total": ts.prop("Total", "child", ts.countEntities(), nil)}, nil)
	_, applied := aggMustApply(t, ts, server, nil, config)
	replan := aggPlan(t, ts, server, applied, config)
	aggNoErrors(t, "second plan", replan.Diagnostics)
	plannedValue, err := replan.PlannedState.Unmarshal(ts.resource)
	if err != nil {
		t.Fatal(err)
	}
	if !plannedValue.Equal(applied.Value) {
		t.Errorf("second plan differs from state:\nplanned %s\nstate   %s", plannedValue, applied.Value)
	}
	aggFailOnForbidden(t, fake)
}

// TestReviewAggregationProperties_CreateReadParity: the state after Create equals the state after Read and after
// Import plus Read, whatever Port adds (type, measureTimeBy, foreign keys), because every path flattens through
// one function.
func TestReviewAggregationProperties_CreateReadParity(t *testing.T) {
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	config := ts.config(map[string]tftypes.Value{
		"total":   ts.prop("Total", "child", ts.countEntities(), map[string]tftypes.Value{"icon": aggString("Metric"), "description": aggString("All of them")}),
		"average": ts.prop("Average", "child", ts.averageEntitiesMethod("day", ""), nil),
		"sum": ts.prop("Sum", "child", ts.aggregateMethod("sum", "size"), map[string]tftypes.Value{
			"query":       aggString(`{"combinator":"and","rules":[{"operator":"=","property":"name","value":"x"}]}`),
			"path_filter": ts.pathFilterValue("parent-bp", "parent"),
		}),
	}, nil)
	_, created := aggMustApply(t, ts, server, nil, config)

	read, diags := aggRead(t, ts, server, created)
	aggNoErrors(t, "ReadResource", diags)
	if !read.Value.Equal(created.Value) {
		t.Fatalf("Read after Create differs:\ncreate %s\nread   %s", created.Value, read.Value)
	}

	fake.seed("foreign", map[string]any{"title": "Set elsewhere", "target": "child", "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}})
	read, diags = aggRead(t, ts, server, created)
	aggNoErrors(t, "ReadResource", diags)
	if !read.Value.Equal(created.Value) {
		t.Fatalf("Read with a foreign key differs:\ncreate %s\nread   %s", created.Value, read.Value)
	}

	// Import reads every key; after the first apply with this configuration the owned keys are the same.
	imported, diags := aggImport(t, ts, server, aggReviewBlueprint)
	aggNoErrors(t, "ImportResourceState", diags)
	afterImport, diags := aggRead(t, ts, server, imported)
	aggNoErrors(t, "ReadResource after import", diags)
	for _, key := range []string{"total", "average", "sum"} {
		want := aggStep(created.Value, "properties", key)
		got := aggStep(afterImport.Value, "properties", key)
		if !want.Equal(got) {
			t.Errorf("key %q after Import plus Read differs:\ncreate %s\nimport %s", key, want, got)
		}
	}
	if aggStep(afterImport.Value, "properties", "foreign").IsNull() {
		t.Error("Read after import must show every key of the blueprint")
	}

	// The data source flattens the same way.
	dsType := ts.dataSource
	found, err := server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: "port_aggregation_properties",
		Config:   aggDynamic(t, dsType, aggObject(dsType, map[string]tftypes.Value{"blueprint": aggString(aggReviewBlueprint)})),
	})
	if err != nil {
		t.Fatal(err)
	}
	aggNoErrors(t, "ReadDataSource", found.Diagnostics)
	data := aggAttributes(t, dsType, found.State)
	for _, key := range []string{"total", "average", "sum"} {
		want := aggStep(created.Value, "properties", key)
		got := aggStep(data["properties"], key)
		if !want.Equal(got) {
			t.Errorf("data source key %q differs:\nresource %s\ndata     %s", key, want, got)
		}
	}
	aggFailOnForbidden(t, fake)
}

// TestReviewAggregationProperties_EmptyServerValues: absent optional fields are a known null, never unknown or
// an empty string, and an empty blueprint removes the resource with a warning.
func TestReviewAggregationProperties_EmptyServerValues(t *testing.T) {
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	config := ts.config(map[string]tftypes.Value{"total": ts.prop("Total", "child", ts.countEntities(), nil)}, nil)
	planned, applied := aggMustApply(t, ts, server, nil, config)

	for _, name := range []string{"icon", "description", "query", "path_filter"} {
		value := aggStep(applied.Value, "properties", "total", name)
		if !value.IsKnown() || !value.IsNull() {
			t.Errorf("%s = %s, want a known null for a value Port does not return", name, value)
		}
	}
	for _, step := range [][]string{{"method", "count_distinct"}, {"method", "average_entities"}, {"method", "average_by_property"}, {"method", "aggregate_by_property"}} {
		value := aggStep(applied.Value, append([]string{"properties", "total"}, step...)...)
		if !value.IsKnown() || !value.IsNull() {
			t.Errorf("%v = %s, want a known null", step, value)
		}
	}
	if !applied.Attributes["force"].IsNull() || !applied.Attributes["force"].IsKnown() {
		t.Errorf("force = %s, want a known null", applied.Attributes["force"])
	}
	if !planned["properties"].IsKnown() {
		t.Fatal("planned properties is unknown")
	}

	// Port answers a path filter without fromBlueprint: it is a known null, and the second plan is empty.
	config = ts.config(map[string]tftypes.Value{
		"total": ts.prop("Total", "child", ts.countEntities(), map[string]tftypes.Value{"path_filter": ts.pathFilterValue("", "parent")}),
	}, nil)
	_, updated := aggMustApply(t, ts, server, applied, config)
	from := aggStep(updated.Value, "properties", "total", "path_filter")
	var elements []tftypes.Value
	if err := from.As(&elements); err != nil || len(elements) != 1 {
		t.Fatalf("path_filter = %s", from)
	}
	if value := aggStep(elements[0], "from_blueprint"); !value.IsKnown() || !value.IsNull() {
		t.Errorf("from_blueprint = %s, want a known null", value)
	}

	// An empty aggregationProperties removes the resource.
	fake.mu.Lock()
	fake.props = map[string]map[string]any{}
	fake.mu.Unlock()
	removed, diags := aggRead(t, ts, server, updated)
	aggNoErrors(t, "ReadResource", diags)
	if !removed.Value.IsNull() {
		t.Error("Read of a blueprint without aggregation properties must remove the resource")
	}
	if !strings.Contains(aggWarnings(diags), "port_aggregation_properties") {
		t.Errorf("Read must warn about the removal, got %q", aggWarnings(diags))
	}
}

// TestReviewAggregationProperties_VolatileValues: measure_time_by is not promised by the plan for a key that
// is created or changed, is known after apply, and is kept for a key that does not change.
func TestReviewAggregationProperties_VolatileValues(t *testing.T) {
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	config := ts.config(map[string]tftypes.Value{
		"average": ts.prop("Average", "child", ts.averageEntitiesMethod("day", ""), nil),
		"other":   ts.prop("Other", "child", ts.countEntities(), nil),
	}, nil)
	planned, created := aggMustApply(t, ts, server, nil, config)

	measure := func(properties tftypes.Value, key string) tftypes.Value {
		return aggStep(properties, key, "method", "average_entities", "measure_time_by")
	}
	if got := measure(planned["properties"], "average"); got.IsKnown() {
		t.Errorf("planned measure_time_by of a new key = %s, want unknown", got)
	}
	if got := measure(aggStep(created.Value, "properties"), "average"); !got.IsKnown() || !got.Equal(aggString("$createdAt")) {
		t.Errorf("measure_time_by after apply = %s, want the value Port stored", got)
	}

	// A title change on another key must not make the unchanged key's measure_time_by unknown.
	changed := ts.config(map[string]tftypes.Value{
		"average": ts.prop("Average", "child", ts.averageEntitiesMethod("day", ""), nil),
		"other":   ts.prop("Other renamed", "child", ts.countEntities(), nil),
	}, nil)
	plan := aggPlan(t, ts, server, created, changed)
	aggNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	plannedChange := aggAttributes(t, ts.resource, plan.PlannedState)
	if got := measure(plannedChange["properties"], "average"); !got.Equal(aggString("$createdAt")) {
		t.Errorf("planned measure_time_by of an unchanged key = %s, want the stored value $createdAt", got)
	}

	// A changed average key without measure_time_by in the configuration is unknown again.
	changedAverage := ts.config(map[string]tftypes.Value{
		"average": ts.prop("Average", "child", ts.averageEntitiesMethod("week", ""), nil),
		"other":   ts.prop("Other", "child", ts.countEntities(), nil),
	}, nil)
	plan = aggPlan(t, ts, server, created, changedAverage)
	aggNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	plannedChange = aggAttributes(t, ts.resource, plan.PlannedState)
	if got := measure(plannedChange["properties"], "average"); got.IsKnown() {
		t.Errorf("planned measure_time_by of a changed key = %s, want unknown", got)
	}

	// After either apply the second plan is empty and no planned known value differs from the stored one.
	_, afterChange := aggMustApply(t, ts, server, created, changed)
	replan := aggPlan(t, ts, server, afterChange, changed)
	value, err := replan.PlannedState.Unmarshal(ts.resource)
	if err != nil {
		t.Fatal(err)
	}
	if !value.Equal(afterChange.Value) {
		t.Errorf("second plan differs from state:\nplanned %s\nstate   %s", value, afterChange.Value)
	}
}

// TestReviewAggregationProperties_NotFound: Read on a missing blueprint, or with every owned key gone, warns,
// keeps the identity and removes the resource; Delete of a missing blueprint or key succeeds, and a Delete that
// Port refuses while the key is still there is an error with the message and trace id.
func TestReviewAggregationProperties_NotFound(t *testing.T) {
	ctx := context.Background()
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)
	config := ts.config(map[string]tftypes.Value{"total": ts.prop("Total", "child", ts.countEntities(), nil)}, nil)
	_, created := aggMustApply(t, ts, server, nil, config)

	destroy := func(state *aggState) (*aggState, []*tfprotov6.Diagnostic) {
		t.Helper()
		_, applied, diags := aggApply(t, ts, server, state, nil)
		return applied, diags
	}

	t.Run("Read of a missing blueprint", func(t *testing.T) {
		fake.mu.Lock()
		fake.exists = false
		fake.mu.Unlock()
		defer func() { fake.mu.Lock(); fake.exists = true; fake.mu.Unlock() }()
		read, diags := aggRead(t, ts, server, created)
		aggNoErrors(t, "ReadResource", diags)
		if !read.Value.IsNull() {
			t.Error("Read must remove the resource from state")
		}
		if !strings.Contains(aggWarnings(diags), "port_aggregation_properties") {
			t.Errorf("Read must warn, got %q", aggWarnings(diags))
		}
		if read.Identity == nil {
			t.Error("Read must keep the identity from prior state")
		}
	})

	t.Run("Read with every owned key gone", func(t *testing.T) {
		fake.mu.Lock()
		stored := fake.props["total"]
		delete(fake.props, "total")
		fake.props["foreign"] = map[string]any{"title": "F", "target": "child", "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}}
		fake.mu.Unlock()
		defer func() {
			fake.mu.Lock()
			fake.props["total"] = stored
			delete(fake.props, "foreign")
			fake.mu.Unlock()
		}()
		read, diags := aggRead(t, ts, server, created)
		aggNoErrors(t, "ReadResource", diags)
		if !read.Value.IsNull() {
			t.Error("Read must remove the resource when no owned key is left, even if the blueprint has other keys")
		}
		if aggWarnings(diags) == "" {
			t.Error("Read must warn about the removal")
		}
	})

	t.Run("Delete of a missing blueprint", func(t *testing.T) {
		fake.mu.Lock()
		fake.exists = false
		before := len(fake.requests)
		fake.mu.Unlock()
		defer func() { fake.mu.Lock(); fake.exists = true; fake.mu.Unlock() }()
		applied, diags := destroy(created)
		aggNoErrors(t, "destroy", diags)
		if !applied.Value.IsNull() {
			t.Error("destroy left state behind")
		}
		for _, request := range fake.recorded()[before:] {
			if request.Method == http.MethodPatch {
				t.Errorf("a PATCH was sent to a missing blueprint: %+v", request)
			}
		}
	})

	t.Run("Delete of a missing key", func(t *testing.T) {
		fake.mu.Lock()
		stored := fake.props["total"]
		delete(fake.props, "total")
		fake.mu.Unlock()
		defer func() { fake.mu.Lock(); fake.props["total"] = stored; fake.mu.Unlock() }()
		before := len(fake.recorded())
		_, diags := destroy(created)
		aggNoErrors(t, "destroy", diags)
		for _, request := range fake.recorded()[before:] {
			if request.Method == http.MethodPatch {
				t.Errorf("a PATCH was sent for a key that is already gone: %+v", request)
			}
		}
	})

	t.Run("Delete refused and the key is gone on re-read", func(t *testing.T) {
		fake.mu.Lock()
		fake.patchFail = &aggFakeFailure{Status: http.StatusUnprocessableEntity, Message: "refused", Apply: true, Times: 1}
		fake.mu.Unlock()
		_, diags := destroy(created)
		aggNoErrors(t, "destroy", diags)
		if fake.has("total") {
			t.Error("the fake did not remove the key")
		}
		fake.seed("total", map[string]any{"title": "Total", "target": "child", "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}})
	})

	t.Run("Delete refused and the key still exists", func(t *testing.T) {
		fake.mu.Lock()
		fake.patchFail = &aggFakeFailure{Status: http.StatusUnprocessableEntity, Message: "the property is used by a scorecard", Times: 1}
		fake.mu.Unlock()
		_, diags := destroy(created)
		errs := aggErrors(diags)
		if !strings.Contains(errs, "used by a scorecard") || !strings.Contains(errs, "trace_id=trace-123") {
			t.Errorf("Delete error = %q, want Port's message and the trace id", errs)
		}
		if !fake.has("total") {
			t.Error("the key must still be stored")
		}
	})
	_ = ctx
	aggFailOnForbidden(t, fake)
}

// TestReviewAggregationProperties_WriteBody pins what the provider writes: one PATCH of exactly the keys that
// are added, changed or removed, each whole, never a key it does not own, never PUT, DELETE or POST (quality
// bar C9, C19) and a deep or a replacing merge ends in the same stored object.
func TestReviewAggregationProperties_WriteBody(t *testing.T) {
	for _, replace := range []bool{false, true} {
		name := "deep merge"
		if replace {
			name = "replace per key"
		}
		t.Run(name, func(t *testing.T) { aggWriteBody(t, replace) })
	}
}

func aggWriteBody(t *testing.T, replace bool) {
	t.Run("create", func(t *testing.T) {
		fake := newAggFake()
		fake.replace = replace
		fake.seed("foreign", map[string]any{"title": "F", "target": "child", "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}})
		server := aggReviewServer(t, fake)
		ts := aggReviewTypes(t, server)
		config := ts.config(map[string]tftypes.Value{
			"total": ts.prop("Total", "child", ts.countEntities(), nil),
			"sum":   ts.prop("Sum", "child", ts.aggregateMethod("sum", "size"), nil),
		}, nil)
		aggMustApply(t, ts, server, nil, config)
		requests := fake.recorded()
		if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPatch {
			t.Fatalf("create requests = %+v, want the conflict check GET then one PATCH", requests)
		}
		if len(requests[1].Body) != 1 {
			t.Fatalf("PATCH body %v has fields besides aggregationProperties", requests[1].Body)
		}
		if got := aggPatchedKeys(requests[1]); !reflect.DeepEqual(got, []string{"sum", "total"}) {
			t.Fatalf("PATCH names %v, want exactly the configured keys", got)
		}
		properties := requests[1].Body["aggregationProperties"].(map[string]any)
		for key, value := range properties {
			object, _ := value.(map[string]any)
			for _, field := range []string{"title", "target", "calculationSpec"} {
				if _, ok := object[field]; !ok {
					t.Errorf("key %q lacks %q in the PATCH body", key, field)
				}
			}
			if _, ok := object["type"]; ok {
				t.Errorf("key %q sends the response-only type field", key)
			}
		}
		aggFailOnForbidden(t, fake)
	})

	t.Run("conflict and force", func(t *testing.T) {
		fake := newAggFake()
		fake.replace = replace
		fake.seed("total", map[string]any{"title": "Set elsewhere", "target": "child", "query": map[string]any{"combinator": "or", "rules": []any{}}, "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}})
		server := aggReviewServer(t, fake)
		ts := aggReviewTypes(t, server)
		config := ts.config(map[string]tftypes.Value{"total": ts.prop("Total", "child", ts.countEntities(), nil)}, nil)
		_, _, diags := aggApply(t, ts, server, nil, config)
		errs := aggErrors(diags)
		for _, want := range []string{"total", aggReviewBlueprint, "terraform import port_aggregation_properties."} {
			if !strings.Contains(errs, want) {
				t.Errorf("conflict error %q does not mention %q", errs, want)
			}
		}
		if len(fake.patches()) != 0 {
			t.Fatalf("a PATCH was sent despite the conflict: %+v", fake.patches())
		}

		forced := ts.config(map[string]tftypes.Value{"total": ts.prop("Total", "child", ts.countEntities(), nil)}, map[string]tftypes.Value{"force": aggBool(true)})
		aggMustApply(t, ts, server, nil, forced)
		stored := fake.stored("total")
		if stored["title"] != "Total" {
			t.Errorf("force did not take the key over: %v", stored)
		}
		if _, ok := stored["query"]; ok {
			t.Errorf("a taken-over key kept a field the configuration does not set: %v", stored)
		}
		aggFailOnForbidden(t, fake)
	})

	t.Run("update delta", func(t *testing.T) {
		fake := newAggFake()
		fake.replace = replace
		server := aggReviewServer(t, fake)
		ts := aggReviewTypes(t, server)
		config := ts.config(map[string]tftypes.Value{
			"a": ts.prop("A", "child", ts.countEntities(), nil),
			"b": ts.prop("B", "child", ts.aggregateMethod("sum", "size"), nil),
		}, nil)
		_, created := aggMustApply(t, ts, server, nil, config)
		fake.seed("foreign", map[string]any{"title": "F", "target": "child", "calculationSpec": map[string]any{"func": "count", "calculationBy": "entities"}})

		// (c) a title change on one key sends one PATCH naming only that key.
		before := len(fake.patches())
		titled := ts.config(map[string]tftypes.Value{
			"a": ts.prop("A renamed", "child", ts.countEntities(), nil),
			"b": ts.prop("B", "child", ts.aggregateMethod("sum", "size"), nil),
		}, nil)
		_, afterTitle := aggMustApply(t, ts, server, created, titled)
		patches := fake.patches()[before:]
		if len(patches) != 1 || !reflect.DeepEqual(aggPatchedKeys(patches[0]), []string{"a"}) {
			t.Fatalf("title change PATCHes = %+v, want one PATCH naming only a", patches)
		}

		// (g) only force changed: no request at all.
		before = len(fake.recorded())
		forced := ts.config(map[string]tftypes.Value{
			"a": ts.prop("A renamed", "child", ts.countEntities(), nil),
			"b": ts.prop("B", "child", ts.aggregateMethod("sum", "size"), nil),
		}, map[string]tftypes.Value{"force": aggBool(true)})
		_, afterForce := aggMustApply(t, ts, server, afterTitle, forced)
		for _, request := range fake.recorded()[before:] {
			if request.Method == http.MethodPatch {
				t.Errorf("a PATCH was sent although only force changed: %+v", request)
			}
		}

		// (d) a key removed from the configuration is sent as null, the foreign key is never named.
		before = len(fake.patches())
		removed := ts.config(map[string]tftypes.Value{"a": ts.prop("A renamed", "child", ts.countEntities(), nil)}, nil)
		_, afterRemove := aggMustApply(t, ts, server, afterForce, removed)
		patches = fake.patches()[before:]
		if len(patches) != 1 || !reflect.DeepEqual(patches[0].Body, map[string]any{"aggregationProperties": map[string]any{"b": nil}}) {
			t.Fatalf("removal PATCHes = %+v, want one PATCH {b: null}", patches)
		}
		if !fake.has("foreign") || !fake.has("a") || fake.has("b") {
			t.Errorf("stored keys = %v, want a and foreign", fake.keys())
		}

		// (h) unchanged keys never appear in a later update body.
		before = len(fake.patches())
		withNew := ts.config(map[string]tftypes.Value{
			"a": ts.prop("A renamed", "child", ts.countEntities(), nil),
			"c": ts.prop("C", "child", ts.countDistinctMethod("name"), nil),
		}, nil)
		aggMustApply(t, ts, server, afterRemove, withNew)
		patches = fake.patches()[before:]
		if len(patches) != 1 || !reflect.DeepEqual(aggPatchedKeys(patches[0]), []string{"c"}) {
			t.Fatalf("adding a key PATCHes = %+v, want one PATCH naming only c", patches)
		}
		aggFailOnForbidden(t, fake)
	})

	t.Run("variant switch and field removal", func(t *testing.T) {
		fake := newAggFake()
		fake.replace = replace
		server := aggReviewServer(t, fake)
		ts := aggReviewTypes(t, server)
		query := `{"combinator":"and","rules":[{"property":"name","operator":"=","value":"x"}]}`
		config := ts.config(map[string]tftypes.Value{
			"k": ts.prop("K", "child", ts.averageEntitiesMethod("day", "$updatedAt"), map[string]tftypes.Value{
				"icon": aggString("Metric"), "description": aggString("Described"), "query": aggString(query), "path_filter": ts.pathFilterValue("parent-bp", "parent"),
			}),
			"other": ts.prop("Other", "child", ts.countEntities(), nil),
		}, nil)
		_, created := aggMustApply(t, ts, server, nil, config)
		if _, ok := fake.stored("k")["pathFilter"]; !ok {
			t.Fatalf("the fake did not store pathFilter: %v", fake.stored("k"))
		}

		// (e) average_entities -> aggregate_by_property: remove first, then set; nothing of the old variant is left.
		before := len(fake.patches())
		switched := ts.config(map[string]tftypes.Value{
			"k": ts.prop("K", "child", ts.aggregateMethod("max", "size"), map[string]tftypes.Value{
				"icon": aggString("Metric"), "description": aggString("Described"), "query": aggString(query), "path_filter": ts.pathFilterValue("parent-bp", "parent"),
			}),
			"other": ts.prop("Other", "child", ts.countEntities(), nil),
		}, nil)
		_, afterSwitch := aggMustApply(t, ts, server, created, switched)
		patches := fake.patches()[before:]
		if len(patches) != 2 {
			t.Fatalf("variant switch PATCHes = %+v, want two (remove, then set)", patches)
		}
		if !reflect.DeepEqual(patches[0].Body, map[string]any{"aggregationProperties": map[string]any{"k": nil}}) {
			t.Errorf("first PATCH = %#v, want {k: null}", patches[0].Body)
		}
		if got := aggPatchedKeys(patches[1]); !reflect.DeepEqual(got, []string{"k"}) {
			t.Errorf("second PATCH names %v, want only k", got)
		}
		spec, _ := fake.stored("k")["calculationSpec"].(map[string]any)
		if spec["func"] != "max" || spec["calculationBy"] != "property" || spec["property"] != "size" {
			t.Errorf("stored calculationSpec = %v, want the max variant", spec)
		}
		for _, stale := range []string{"averageOf", "measureTimeBy"} {
			if _, ok := spec[stale]; ok {
				t.Errorf("stored calculationSpec kept %q of the previous variant: %v", stale, spec)
			}
		}

		// (f) query, path_filter, icon and description removed: two writes again, the stored key holds neither.
		before = len(fake.patches())
		bare := ts.config(map[string]tftypes.Value{
			"k":     ts.prop("K", "child", ts.aggregateMethod("max", "size"), nil),
			"other": ts.prop("Other", "child", ts.countEntities(), nil),
		}, nil)
		_, afterBare := aggMustApply(t, ts, server, afterSwitch, bare)
		if got := len(fake.patches()[before:]); got != 2 {
			t.Fatalf("field removal sent %d PATCHes, want two", got)
		}
		for _, stale := range []string{"query", "pathFilter", "icon", "description"} {
			if _, ok := fake.stored("k")[stale]; ok {
				t.Errorf("stored key kept %q after it was removed from the configuration: %v", stale, fake.stored("k"))
			}
		}
		if !fake.has("other") {
			t.Error("another key of the configuration was removed")
		}
		// A plain title change afterwards is a single write again (no removal path).
		before = len(fake.patches())
		titled := ts.config(map[string]tftypes.Value{
			"k":     ts.prop("K again", "child", ts.aggregateMethod("max", "size"), nil),
			"other": ts.prop("Other", "child", ts.countEntities(), nil),
		}, nil)
		aggMustApply(t, ts, server, afterBare, titled)
		if got := len(fake.patches()[before:]); got != 1 {
			t.Errorf("a title change sent %d PATCHes, want one", got)
		}
		aggFailOnForbidden(t, fake)
	})
}

var aggCountSpec = map[string]any{"func": "count", "calculationBy": "entities"}

// TestReviewAggregationProperties_ImportOwnership: after an import, no request names a key
// the configuration does not set (not even as null), the key is absent from state after the apply, a key that
// another tool adds later never enters state, and destroy removes only the keys the apply recorded as owned.
func TestReviewAggregationProperties_ImportOwnership(t *testing.T) {
	fake := newAggFake()
	fake.seed("a", map[string]any{"title": "A", "target": "child", "calculationSpec": aggCountSpec})
	fake.seed("b", map[string]any{"title": "B", "target": "child", "calculationSpec": aggCountSpec})
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	imported, diags := aggImport(t, ts, server, aggReviewBlueprint)
	aggNoErrors(t, "ImportResourceState", diags)
	if _, ok := aggOwned(t, imported.Private); ok {
		t.Fatalf("private state after import = %s, want no record: nothing is owned until the configuration names it", imported.Private)
	}
	afterImport, diags := aggRead(t, ts, server, imported)
	aggNoErrors(t, "ReadResource after import", diags)
	for _, key := range []string{"a", "b"} {
		if aggStep(afterImport.Value, "properties", key).IsNull() {
			t.Fatalf("Read after import must show every key, %q is missing", key)
		}
	}
	if _, ok := aggOwned(t, afterImport.Private); ok {
		t.Fatal("Read after import must not record ownership")
	}

	config := ts.config(map[string]tftypes.Value{"a": ts.prop("A", "child", ts.countEntities(), nil)}, nil)
	plan := aggPlan(t, ts, server, afterImport, config)
	aggNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	if keys, ok := aggOwned(t, plan.PlannedPrivate); !ok || !reflect.DeepEqual(keys, []string{"a"}) {
		t.Fatalf("planned private owned keys = %v (record %v), want [a]", keys, ok)
	}
	if !strings.Contains(aggWarnings(plan.Diagnostics), "b") {
		t.Errorf("the plan must warn that b stays in Port, got %q", aggWarnings(plan.Diagnostics))
	}

	before := len(fake.recorded())
	_, applied := aggMustApply(t, ts, server, afterImport, config)
	for _, request := range fake.recorded()[before:] {
		properties, _ := request.Body["aggregationProperties"].(map[string]any)
		if _, named := properties["b"]; named {
			t.Errorf("request %s names the key b, which the configuration does not set: %v", request.Method, request.Body)
		}
	}
	if !fake.has("b") {
		t.Fatal("the unconfigured key b was removed")
	}
	if !aggStep(applied.Value, "properties", "b").IsNull() {
		t.Error("the unconfigured key b stayed in state")
	}
	if keys, ok := aggOwned(t, applied.Private); !ok || !reflect.DeepEqual(keys, []string{"a"}) {
		t.Errorf("owned keys after the apply = %v (record %v), want [a]", keys, ok)
	}

	fake.seed("c", map[string]any{"title": "C", "target": "child", "calculationSpec": aggCountSpec})
	read, diags := aggRead(t, ts, server, applied)
	aggNoErrors(t, "ReadResource", diags)
	if !aggStep(read.Value, "properties", "c").IsNull() {
		t.Error("a key another tool added later entered state")
	}
	if !read.Value.Equal(applied.Value) {
		t.Errorf("Read after another tool's write changed state:\nbefore %s\nafter  %s", applied.Value, read.Value)
	}
	replan := aggPlan(t, ts, server, read, config)
	replanned, err := replan.PlannedState.Unmarshal(ts.resource)
	if err != nil {
		t.Fatal(err)
	}
	if !replanned.Equal(read.Value) {
		t.Errorf("second plan is not empty:\nplanned %s\nstate   %s", replanned, read.Value)
	}

	_, destroyed, diags := aggApply(t, ts, server, read, nil)
	aggNoErrors(t, "destroy", diags)
	if !destroyed.Value.IsNull() {
		t.Fatal("destroy left state behind")
	}
	patches := fake.patches()
	last := patches[len(patches)-1]
	if !reflect.DeepEqual(last.Body, map[string]any{"aggregationProperties": map[string]any{"a": nil}}) {
		t.Errorf("destroy PATCH = %#v, want only {a: null}", last.Body)
	}
	if !fake.has("b") || !fake.has("c") || fake.has("a") {
		t.Errorf("stored keys after destroy = %v, want b and c to survive and a to go", fake.keys())
	}
	aggFailOnForbidden(t, fake)
}

// TestReviewAggregationProperties_ImportThenDestroyOwnsNothing: an imported resource whose plan is empty has no
// owned key, so destroy removes nothing and says so (D9, never delete an unowned key).
func TestReviewAggregationProperties_ImportThenDestroyOwnsNothing(t *testing.T) {
	fake := newAggFake()
	fake.seed("a", map[string]any{"title": "A", "target": "child", "calculationSpec": aggCountSpec})
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	imported, _ := aggImport(t, ts, server, aggReviewBlueprint)
	afterImport, diags := aggRead(t, ts, server, imported)
	aggNoErrors(t, "ReadResource after import", diags)

	// The configuration equals what the blueprint holds, so the import plan is a no-op.
	config := ts.config(map[string]tftypes.Value{"a": ts.prop("A", "child", ts.countEntities(), nil)}, nil)
	plan := aggPlan(t, ts, server, afterImport, config)
	aggNoErrors(t, "PlanResourceChange", plan.Diagnostics)
	planned, err := plan.PlannedState.Unmarshal(ts.resource)
	if err != nil {
		t.Fatal(err)
	}
	if !planned.Equal(afterImport.Value) {
		t.Fatalf("the import plan is not a no-op:\nplanned %s\nstate   %s", planned, afterImport.Value)
	}

	// No apply happened, so the planned record was not persisted: destroy has nothing recorded.
	before := len(fake.recorded())
	_, destroyed, diags := aggApply(t, ts, server, afterImport, nil)
	aggNoErrors(t, "destroy", diags)
	if !destroyed.Value.IsNull() {
		t.Fatal("destroy left state behind")
	}
	for _, request := range fake.recorded()[before:] {
		if request.Method == http.MethodPatch {
			t.Errorf("destroy of an unowned key sent a write: %+v", request)
		}
	}
	if !fake.has("a") {
		t.Error("destroy removed a key it never owned")
	}
	if !strings.Contains(aggWarnings(diags), "owns no key") {
		t.Errorf("destroy must say it removed nothing, got %q", aggWarnings(diags))
	}
}
