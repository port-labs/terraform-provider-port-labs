package page

import (
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPageToPortBodyPreservesNumberChartDurationFormatting(t *testing.T) {
	widget := map[string]any{
		"type":               "entities-number-chart",
		"title":              "Lead time",
		"blueprint":          "service",
		"chartType":          "displaySingleProperty",
		"entity":             "my_service",
		"property":           "lead_time_seconds",
		"unit":               "none",
		"displayFormatting":  "duration",
		"durationSourceUnit": "minutes",
	}
	widgetJSON, err := json.Marshal(widget)
	if err != nil {
		t.Fatal(err)
	}

	body, err := PageToPortBody(&PageModel{
		Identifier: types.StringValue("lead_time_dashboard_page"),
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
	if got["displayFormatting"] != "duration" {
		t.Fatalf("displayFormatting: got %v, want duration", got["displayFormatting"])
	}
	if got["durationSourceUnit"] != "minutes" {
		t.Fatalf("durationSourceUnit: got %v, want minutes", got["durationSourceUnit"])
	}
}