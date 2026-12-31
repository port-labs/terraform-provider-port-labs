// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestAggregationPropertiesValidators_Rules runs ValidateResourceConfig for every plan-time rule of the PRD
// (section 6, Validation): each bad value is an error at the exact attribute path, and the boundary value next to
// it is accepted.
func TestAggregationPropertiesValidators_Rules(t *testing.T) {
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
	one := func(prop tftypes.Value) map[string]tftypes.Value {
		return ts.config(map[string]tftypes.Value{"k": prop}, nil)
	}
	count := ts.countEntities()
	long := func(n int) string { return strings.Repeat("a", n) }
	multibyte := strings.Repeat("é", 100)
	pathFilter := func(paths ...string) tftypes.Value {
		var path []tftypes.Value
		for _, p := range paths {
			path = append(path, aggString(p))
		}
		return aggObject(ts.pathFilter, map[string]tftypes.Value{"path": tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, path)})
	}
	list := func(entries ...tftypes.Value) tftypes.Value {
		return tftypes.NewValue(tftypes.List{ElementType: ts.pathFilter}, entries)
	}

	type rule struct {
		name   string
		config map[string]tftypes.Value
		path   []string // substrings the attribute path of the error must contain; nil when valid
	}
	rules := []rule{
		{"empty properties", ts.config(map[string]tftypes.Value{}, nil), []string{"properties"}},
		{"key with a space", ts.config(map[string]tftypes.Value{"a b": ts.prop("T", "child", count, nil)}, nil), []string{"properties"}},
		{"key of 101 characters", ts.config(map[string]tftypes.Value{long(101): ts.prop("T", "child", count, nil)}, nil), []string{"properties"}},
		{"key of 100 characters", ts.config(map[string]tftypes.Value{long(100): ts.prop("T", "child", count, nil)}, nil), nil},
		{"title of 101 characters", one(ts.prop(long(101), "child", count, nil)), []string{"properties", "title"}},
		{"title of 100 characters", one(ts.prop(long(100), "child", count, nil)), nil},
		{"title of 100 multibyte characters", one(ts.prop(multibyte, "child", count, nil)), nil},
		{"empty title", one(ts.prop("", "child", count, nil)), []string{"title"}},
		{"no method variant", one(ts.prop("T", "child", aggObject(ts.method, nil), nil)), []string{"count_entities"}},
		{"two method variants", one(ts.prop("T", "child", aggObject(ts.method, map[string]tftypes.Value{
			"count_entities": aggBool(true),
			"count_distinct": aggObject(ts.countDistinct, map[string]tftypes.Value{"property": aggString("size")}),
		}), nil)), []string{"count_entities"}},
		{"count_entities false", one(ts.prop("T", "child", aggObject(ts.method, map[string]tftypes.Value{"count_entities": aggBool(false)}), nil)), []string{"count_entities"}},
		{"average_of year", one(ts.prop("T", "child", ts.averageEntitiesMethod("year", ""), nil)), []string{"average_of"}},
		{"average_of total", one(ts.prop("T", "child", ts.averageEntitiesMethod("total", ""), nil)), nil},
		{"average_by_property average_of month", one(ts.prop("T", "child", ts.averageByPropertyMethod("size", "month", ""), nil)), nil},
		{"func avg", one(ts.prop("T", "child", ts.aggregateMethod("avg", "size"), nil)), []string{"func"}},
		{"func median", one(ts.prop("T", "child", ts.aggregateMethod("median", "size"), nil)), nil},
		{"empty property", one(ts.prop("T", "child", ts.aggregateMethod("sum", ""), nil)), []string{"property"}},
		{"two path_filter items", one(ts.prop("T", "child", count, map[string]tftypes.Value{"path_filter": list(pathFilter("p"), pathFilter("q"))})), []string{"path_filter"}},
		{"empty path_filter", one(ts.prop("T", "child", count, map[string]tftypes.Value{"path_filter": list()})), []string{"path_filter"}},
		{"empty path", one(ts.prop("T", "child", count, map[string]tftypes.Value{"path_filter": list(pathFilter())})), []string{"path_filter", "path"}},
		{"empty path element", one(ts.prop("T", "child", count, map[string]tftypes.Value{"path_filter": list(pathFilter(""))})), []string{"path_filter", "path"}},
		{"valid path_filter", one(ts.prop("T", "child", count, map[string]tftypes.Value{"path_filter": list(pathFilter("p"))})), nil},
		{"query array", one(ts.prop("T", "child", count, map[string]tftypes.Value{"query": aggString("[1]")})), []string{"query"}},
		{"query string", one(ts.prop("T", "child", count, map[string]tftypes.Value{"query": aggString(`"x"`)})), []string{"query"}},
		{"query null", one(ts.prop("T", "child", count, map[string]tftypes.Value{"query": aggString("null")})), []string{"query"}},
		{"query object", one(ts.prop("T", "child", count, map[string]tftypes.Value{"query": aggString(`{"combinator":"and","rules":[]}`)})), nil},
		{"blueprint dotdot", func() map[string]tftypes.Value {
			c := one(ts.prop("T", "child", count, nil))
			c["blueprint"] = aggString("..")
			return c
		}(), []string{"blueprint"}},
		{"blueprint with a space", func() map[string]tftypes.Value {
			c := one(ts.prop("T", "child", count, nil))
			c["blueprint"] = aggString("a b")
			return c
		}(), []string{"blueprint"}},
		{"blueprint of 101 characters", func() map[string]tftypes.Value {
			c := one(ts.prop("T", "child", count, nil))
			c["blueprint"] = aggString(long(101))
			return c
		}(), []string{"blueprint"}},
		{"blueprint of 100 non-ASCII letters", func() map[string]tftypes.Value {
			c := one(ts.prop("T", "child", count, nil))
			c["blueprint"] = aggString(multibyte)
			return c
		}(), nil},
		{"target dotdot", one(ts.prop("T", "..", count, nil)), []string{"target"}},
		{"target with a space", one(ts.prop("T", "a b", count, nil)), []string{"target"}},
		{"target of 101 characters", one(ts.prop("T", long(101), count, nil)), []string{"target"}},
	}
	for _, tc := range rules {
		t.Run(tc.name, func(t *testing.T) {
			diags := validate(tc.config)
			if tc.path == nil {
				if errs := aggErrors(diags); errs != "" {
					t.Fatalf("a valid value was rejected: %s", errs)
				}
				return
			}
			var attributeErrors []string
			for _, d := range diags {
				if d.Severity == tfprotov6.DiagnosticSeverityError && d.Attribute != nil {
					attributeErrors = append(attributeErrors, d.Attribute.String()+" | "+d.Summary+": "+d.Detail)
				}
			}
			if len(attributeErrors) == 0 {
				t.Fatalf("no attribute error, diagnostics: %q", aggErrors(diags))
			}
			joined := strings.Join(attributeErrors, "\n")
			for _, want := range tc.path {
				if !strings.Contains(joined, want) {
					t.Errorf("errors %q do not mention %q at the attribute path", joined, want)
				}
			}
			t.Logf("%s", joined)
		})
	}
}
