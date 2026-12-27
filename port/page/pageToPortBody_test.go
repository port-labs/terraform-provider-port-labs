package page

import (
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPageToPortBody_preservesRelationPathDatasetInMultiLineChart(t *testing.T) {
	widget := map[string]any{
		"id":           "deploymentsOverTime",
		"type":         "multi-line-chart",
		"timeInterval": "day",
		"lines": []any{
			map[string]any{
				"chartType":     "countEntities",
				"blueprint":     "deployment",
				"func":          "count",
				"measureTimeBy": "$createdAt",
				"dataset": map[string]any{
					"combinator": "and",
					"rules": []any{
						map[string]any{
							"operator": "matchAny",
							"property": map[string]any{
								"path":          []any{"service"},
								"fromBlueprint": "deployment",
							},
							"value": "backend_api",
						},
					},
				},
			},
		},
	}
	widgetJSON, err := json.Marshal(widget)
	if err != nil {
		t.Fatal(err)
	}

	body, err := PageToPortBody(&PageModel{
		Identifier: types.StringValue("deployments_per_day_by_service"),
		Type:       types.StringValue("dashboard"),
		Widgets: types.ListValueMust(types.StringType, []attr.Value{
			types.StringValue(string(widgetJSON)),
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if body.Widgets == nil || len(*body.Widgets) != 1 {
		t.Fatalf("expected one widget, got %#v", body.Widgets)
	}

	got := (*body.Widgets)[0]
	lines, ok := got["lines"].([]any)
	if !ok || len(lines) != 1 {
		t.Fatalf("lines: got %#v", got["lines"])
	}
	line, ok := lines[0].(map[string]any)
	if !ok {
		t.Fatalf("line: got %#v", lines[0])
	}
	dataset, ok := line["dataset"].(map[string]any)
	if !ok {
		t.Fatalf("dataset: got %#v", line["dataset"])
	}
	rules, ok := dataset["rules"].([]any)
	if !ok || len(rules) != 1 {
		t.Fatalf("rules: got %#v", dataset["rules"])
	}
	rule, ok := rules[0].(map[string]any)
	if !ok {
		t.Fatalf("rule: got %#v", rules[0])
	}
	if rule["operator"] != "matchAny" {
		t.Fatalf("operator: got %v, want matchAny", rule["operator"])
	}
	property, ok := rule["property"].(map[string]any)
	if !ok {
		t.Fatalf("property: got %#v", rule["property"])
	}
	if property["fromBlueprint"] != "deployment" {
		t.Fatalf("fromBlueprint: got %v, want deployment", property["fromBlueprint"])
	}
}