// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPageDashboardLayoutValidation(t *testing.T) {
	tests := []struct {
		name   string
		widget string
		valid  bool
	}{
		{"valid", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}`, true},
		{"nested", `{"type":"grouper","displayMode":"tabs","groups":[{"title":"A","widgets":[{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}]}]}`, true},
		{"height", `{"type":"dashboard-widget","layout":[{"height":399,"columns":[{"id":"a","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}`, false},
		{"too_many_columns", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":3},{"id":"b","size":3},{"id":"c","size":3},{"id":"d","size":3},{"id":"e","size":3}]}],"widgets":[{"id":"a","type":"markdown","title":"A"},{"id":"b","type":"markdown","title":"B"},{"id":"c","type":"markdown","title":"C"},{"id":"d","type":"markdown","title":"D"},{"id":"e","type":"markdown","title":"E"}]}`, false},
		{"fractional_size", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":11.5}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}`, false},
		{"size_range", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":2}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}`, false},
		{"size_sum", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":11}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}`, false},
		{"duplicate_children", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"},{"id":"a","type":"markdown","title":"B"}]}`, false},
		{"unknown_child", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"b","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}`, false},
		{"unreferenced_child", `{"type":"dashboard-widget","layout":[{"height":400,"columns":[{"id":"a","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"},{"id":"b","type":"markdown","title":"B"}]}`, false},
		{"nested_invalid", `{"type":"grouper","displayMode":"tabs","groups":[{"title":"A","widgets":[{"type":"dashboard-widget","layout":[{"height":399,"columns":[{"id":"a","size":12}]}],"widgets":[{"id":"a","type":"markdown","title":"A"}]}]}]}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := &validator.StringResponse{}
			pageJSONValidator("widgets").ValidateString(context.Background(), validator.StringRequest{
				ConfigValue: types.StringValue(tt.widget),
			}, response)
			if response.Diagnostics.HasError() == tt.valid {
				t.Fatalf("valid=%t diagnostics=%v", tt.valid, response.Diagnostics)
			}
		})
	}
}

func TestPageFilterQueryPinnedSchemaConflict(t *testing.T) {
	// The pinned allOf requires combinator/rules in one strict object while
	// another strict object allows only blueprint. Their intersection is empty.
	filter := map[string]any{
		"identifier": "example", "title": "Example",
		"query": map[string]any{"combinator": "and", "rules": []any{}},
	}
	data, err := json.Marshal(filter)
	if err != nil {
		t.Fatal(err)
	}
	response := &validator.StringResponse{}
	pageJSONValidator("page_filters").ValidateString(context.Background(), validator.StringRequest{
		ConfigValue: types.StringValue(string(data)),
	}, response)
	if !response.Diagnostics.HasError() {
		t.Fatal("the pinned strict allOf intersection unexpectedly accepted the query")
	}
}
