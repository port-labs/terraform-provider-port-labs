// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

func aggString2(v string) *string { return &v }

func TestAggregationPropertiesRemovalPaths(t *testing.T) {
	base := portclient.AggregationProperty{
		Title: "T", Target: "child",
		CalculationSpec: portclient.AggregationCalculationSpec{Func: "average", CalculationBy: "entities", AverageOf: "day", MeasureTimeBy: "$createdAt"},
	}
	withExtras := base
	withExtras.Icon = aggString2("Metric")
	withExtras.Description = aggString2("D")
	withExtras.Query = []byte(`{"combinator":"and","rules":[]}`)
	withExtras.PathFilter = []portclient.AggregationPathFilter{{Path: []string{"parent"}, FromBlueprint: aggString2("parent-bp")}}

	withoutFrom := withExtras
	withoutFrom.PathFilter = []portclient.AggregationPathFilter{{Path: []string{"parent"}}}

	count := portclient.AggregationProperty{Title: "T", Target: "child", CalculationSpec: portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "entities"}}
	sum := portclient.AggregationProperty{Title: "T", Target: "child", CalculationSpec: portclient.AggregationCalculationSpec{Func: "sum", CalculationBy: "property", Property: "size"}}
	averageNoMeasure := base
	averageNoMeasure.CalculationSpec.MeasureTimeBy = ""
	renamed := base
	renamed.Title = "Other"

	cases := map[string]struct {
		old, updated portclient.AggregationProperty
		changed      bool
		removal      []string
	}{
		"equal objects":               {base, base, false, nil},
		"title change":                {base, renamed, true, nil},
		"unconfigured measureTimeBy":  {base, averageNoMeasure, false, nil},
		"fields removed":              {withExtras, base, true, []string{"description", "icon", "pathFilter", "query"}},
		"nested fromBlueprint":        {withExtras, withoutFrom, true, []string{"pathFilter[0].fromBlueprint"}},
		"variant switch drops fields": {base, sum, true, []string{"calculationSpec.averageOf"}},
		"count to sum adds only":      {count, sum, true, nil},
		"sum to count drops property": {sum, count, true, []string{"calculationSpec.property"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			changed, removal := aggregationPropertiesDiff(tc.old, tc.updated)
			if changed != tc.changed {
				t.Errorf("changed = %v, want %v", changed, tc.changed)
			}
			if !reflect.DeepEqual(removal, tc.removal) {
				t.Errorf("removal paths = %v, want %v", removal, tc.removal)
			}
		})
	}
}

func TestAggregationPropertiesBuildSteps(t *testing.T) {
	count := portclient.AggregationProperty{Title: "T", Target: "child", CalculationSpec: portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "entities"}}
	withIcon := count
	withIcon.Icon = aggString2("Metric")

	// A new key and a removal are one write.
	steps := aggregationPropertiesBuildSteps(map[string]portclient.AggregationProperty{"a": count}, nil, []string{"b"})
	if len(steps) != 1 || steps[0]["b"] != nil || steps[0]["a"] == nil {
		t.Fatalf("steps = %+v, want one step setting a and removing b", steps)
	}
	// A field removed from an existing key makes two writes: remove, then set.
	steps = aggregationPropertiesBuildSteps(map[string]portclient.AggregationProperty{"a": count}, map[string]portclient.AggregationProperty{"a": withIcon}, nil)
	if len(steps) != 2 || len(steps[0]) != 1 || steps[0]["a"] != nil || steps[1]["a"] == nil {
		t.Fatalf("steps = %+v, want remove a, then set a", steps)
	}
	// Nothing to do is no write.
	if steps = aggregationPropertiesBuildSteps(nil, nil, nil); len(steps) != 0 {
		t.Fatalf("steps = %+v, want none", steps)
	}
}

func TestAggregationPropertiesFlattenRejectsUnsupportedSpec(t *testing.T) {
	_, err := aggregationPropertiesFlattenProperty(portclient.AggregationProperty{
		Title: "T", Target: "child", CalculationSpec: portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "property"},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported calculationSpec") || !strings.Contains(err.Error(), "calculationBy=\"property\"") {
		t.Fatalf("error = %v, want one naming the unsupported func and calculationBy", err)
	}
}

func TestAggregationPropertiesCanonicalQuery(t *testing.T) {
	object, err := aggregationPropertiesFlattenProperty(portclient.AggregationProperty{
		Title: "T", Target: "child", CalculationSpec: portclient.AggregationCalculationSpec{Func: "count", CalculationBy: "entities"},
		Query: []byte(`{ "rules": [ {"value": 1.50, "property": "x", "operator": "="} ], "combinator": "and" }`),
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := object.Attributes()["query"].(interface{ ValueString() string })
	want := `{"combinator":"and","rules":[{"operator":"=","property":"x","value":1.50}]}`
	if got.ValueString() != want {
		t.Errorf("query = %s, want %s (sorted keys, compact, numbers kept)", got.ValueString(), want)
	}
}

// TestAggregationPropertiesSchemaShapes: the data source exposes the same nested attribute names and types as
// the resource, and both match the element type the flatten builds.
func TestAggregationPropertiesSchemaShapes(t *testing.T) {
	resourceType := aggregationPropertiesResourceSchema().Attributes["properties"].GetType()
	dataType := aggregationPropertiesDataSourceSchema().Attributes["properties"].GetType()
	want := types.MapType{ElemType: aggregationPropertiesPropertyType()}
	if !resourceType.Equal(want) {
		t.Errorf("resource properties type = %s, want %s", resourceType, want)
	}
	if !dataType.Equal(want) {
		t.Errorf("data source properties type = %s, want %s", dataType, want)
	}

	for name, attribute := range aggregationPropertiesResourceSchema().Attributes {
		if attribute.IsComputed() && !attribute.IsOptional() {
			t.Errorf("resource attribute %q is Computed only: the resource has no id and no computed top-level attribute", name)
		}
	}
	if _, ok := aggregationPropertiesResourceSchema().Attributes["id"]; ok {
		t.Error("the resource must not have an id attribute")
	}
	if aggregationPropertiesResourceSchema().Version != 0 {
		t.Error("the resource schema version must be 0: there is no state upgrader (owner decision W)")
	}
}

func TestAggregationPropertiesDataSource(t *testing.T) {
	ctx := context.Background()
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)
	read := func(blueprint string) *tfprotov6.ReadDataSourceResponse {
		t.Helper()
		resp, err := server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{
			TypeName: "port_aggregation_properties",
			Config:   aggDynamic(t, ts.dataSource, aggObject(ts.dataSource, map[string]tftypes.Value{"blueprint": aggString(blueprint)})),
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	if errs := aggErrors(read("missing").Diagnostics); !strings.Contains(errs, "not found") {
		t.Errorf("unknown blueprint error = %q, want a not found error", errs)
	}
	if errs := aggErrors(read(aggReviewBlueprint).Diagnostics); !strings.Contains(errs, "no aggregation properties") {
		t.Errorf("empty blueprint error = %q, want a no aggregation properties error", errs)
	}
	fake.seed("n", map[string]any{"title": "N", "target": "child", "calculationSpec": map[string]any{"func": "countDistinct", "calculationBy": "entities", "property": "name"}})
	resp := read(aggReviewBlueprint)
	aggNoErrors(t, "ReadDataSource", resp.Diagnostics)
	data := aggAttributes(t, ts.dataSource, resp.State)
	if got := aggStep(data["properties"], "n", "method", "count_distinct", "property"); !got.Equal(aggString("name")) {
		t.Errorf("count_distinct.property = %s, want name", got)
	}
}

func TestAggregationPropertiesImport(t *testing.T) {
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)

	imported, diags := aggImport(t, ts, server, aggReviewBlueprint)
	aggNoErrors(t, "ImportResourceState", diags)
	if !imported.Attributes["blueprint"].Equal(aggString(aggReviewBlueprint)) {
		t.Errorf("blueprint = %s, want %s", imported.Attributes["blueprint"], aggReviewBlueprint)
	}
	if imported.Identity == nil {
		t.Error("import must set the identity")
	}
	if _, hasID := ts.resource.AttributeTypes["id"]; hasID {
		t.Error("the resource must not have an id")
	}

	// By identity (Terraform 1.12+): an import with the identity and no ID.
	resp, err := server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "port_aggregation_properties",
		Identity: imported.Identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	aggNoErrors(t, "ImportResourceState by identity", resp.Diagnostics)
	if len(resp.ImportedResources) != 1 {
		t.Fatalf("imported %d resources by identity, want 1", len(resp.ImportedResources))
	}

	for _, id := range []string{"..", ".", "a,b", "a b", ""} {
		_, diags := aggImport(t, ts, server, id)
		if errs := aggErrors(diags); !strings.Contains(errs, "expected <blueprint>") {
			t.Errorf("import ID %q: error = %q, want one naming the expected format", id, errs)
		}
	}
}

// TestAggregationPropertiesErrors: Port's rejections reach the user with their message and trace id, on the
// attribute they concern when it can be named.
func TestAggregationPropertiesErrors(t *testing.T) {
	fake := newAggFake()
	server := aggReviewServer(t, fake)
	ts := aggReviewTypes(t, server)
	config := ts.config(map[string]tftypes.Value{
		"k":     ts.prop("K", "unrelated", ts.countEntities(), nil),
		"other": ts.prop("Other", "child", ts.countEntities(), nil),
	}, nil)

	fake.patchFail = &aggFakeFailure{Status: http.StatusUnprocessableEntity, Message: "aggregation property k: target blueprint must be related to the source blueprint", Times: 1}
	_, _, diags := aggApply(t, ts, server, nil, config)
	var found *tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			found = d
		}
	}
	if found == nil {
		t.Fatal("no error for a rejected write")
	}
	text := found.Summary + " " + found.Detail
	if !strings.Contains(text, "target blueprint must be related to the source blueprint") || !strings.Contains(text, "trace_id=trace-123") {
		t.Errorf("error = %q, want Port's message and the trace id", text)
	}
	if found.Attribute == nil || !strings.Contains(found.Attribute.String(), `properties`) || !strings.Contains(found.Attribute.String(), `"k"`) {
		t.Errorf("error attribute = %v, want properties[\"k\"]", found.Attribute)
	}

	fake.patchFail = &aggFakeFailure{Status: http.StatusNotFound, Message: "blueprint vanished", Times: 1}
	_, _, diags = aggApply(t, ts, server, nil, config)
	var notFound *tfprotov6.Diagnostic
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			notFound = d
		}
	}
	if notFound == nil || notFound.Attribute == nil || notFound.Attribute.String() != `AttributeName("blueprint")` {
		t.Errorf("a 404 on a write must be an error on blueprint, got %+v", notFound)
	}

	// A blueprint that does not exist fails Create on blueprint, with no write.
	fake.mu.Lock()
	fake.exists = false
	fake.mu.Unlock()
	before := len(fake.patches())
	_, _, diags = aggApply(t, ts, server, nil, config)
	if errs := aggErrors(diags); !strings.Contains(errs, "Create the blueprint first") {
		t.Errorf("error = %q, want a hint to create the blueprint", errs)
	}
	if len(fake.patches()) != before {
		t.Error("a write was sent to a blueprint that does not exist")
	}
}

// TestAggregationPropertiesServerError: a PATCH that fails with 5xx is never sent again; one GET decides
// whether it took effect.
func TestAggregationPropertiesServerError(t *testing.T) {
	config := func(ts aggTypes) map[string]tftypes.Value {
		return ts.config(map[string]tftypes.Value{"k": ts.prop("K", "child", ts.countEntities(), nil)}, nil)
	}

	t.Run("stored", func(t *testing.T) {
		fake := newAggFake()
		fake.patchFail = &aggFakeFailure{Status: http.StatusBadGateway, Message: "upstream failed after writing", Apply: true, Times: 1}
		server := aggReviewServer(t, fake)
		ts := aggReviewTypes(t, server)
		_, applied := aggMustApply(t, ts, server, nil, config(ts))
		if len(fake.patches()) != 1 {
			t.Fatalf("PATCHes = %d, want exactly one: a write is never sent again after a 5xx", len(fake.patches()))
		}
		if aggStep(applied.Value, "properties", "k").IsNull() {
			t.Error("the key Port stored before answering 5xx is not in state")
		}
	})

	t.Run("not stored", func(t *testing.T) {
		fake := newAggFake()
		fake.patchFail = &aggFakeFailure{Status: http.StatusInternalServerError, Message: "boom", Times: 1}
		server := aggReviewServer(t, fake)
		ts := aggReviewTypes(t, server)
		_, applied, diags := aggApply(t, ts, server, nil, config(ts))
		if errs := aggErrors(diags); !strings.Contains(errs, "boom") {
			t.Errorf("error = %q, want the original 5xx error", errs)
		}
		if len(fake.patches()) != 1 {
			t.Errorf("PATCHes = %d, want exactly one", len(fake.patches()))
		}
		if !applied.Value.IsNull() {
			t.Error("a failed create must leave no state")
		}
	})
}
