// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPageFlattenUnconfiguredServerEmpties(t *testing.T) {
	prior := pageModel{
		Widgets: types.ListNull(types.StringType), PageFilters: types.ListNull(types.StringType),
		PageFilterPresets: types.ListNull(types.StringType), RequiredQueryParams: types.ListNull(types.StringType),
		PageDateFilter: types.StringNull(),
	}
	result, diags := flattenPage(context.Background(), map[string]any{
		"identifier": "example", "type": "dashboard", "widgets": []any{}, "pageFilters": []any{},
		"pageFilterPresets": []any{}, "requiredQueryParams": []any{}, "pageDateFilter": map[string]any{},
	}, prior)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if !result.Widgets.IsNull() || !result.PageFilters.IsNull() || !result.PageFilterPresets.IsNull() ||
		!result.RequiredQueryParams.IsNull() || !result.PageDateFilter.IsNull() {
		t.Fatalf("server-added empty values must be known null: %#v", result)
	}
}

func TestPageFlattenConfiguredEmptyList(t *testing.T) {
	empty, diags := types.ListValue(types.StringType, nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	prior := pageModel{Widgets: empty}
	result, diags := flattenPage(context.Background(), map[string]any{
		"identifier": "example", "type": "dashboard", "widgets": []any{},
	}, prior)
	if diags.HasError() || !result.Widgets.Equal(empty) {
		t.Fatalf("configured empty list must remain empty: %#v, %v", result.Widgets, diags)
	}
}

func TestPageFlattenConfiguredEmptyString(t *testing.T) {
	prior := pageModel{Title: types.StringValue("")}
	for name, data := range map[string]map[string]any{
		"omitted": {"identifier": "example", "type": "dashboard"},
		"empty":   {"identifier": "example", "type": "dashboard", "title": ""},
	} {
		result, diags := flattenPage(context.Background(), data, prior)
		if diags.HasError() || result.Title.IsNull() || result.Title.ValueString() != "" {
			t.Fatalf("%s: configured empty string must be kept: %#v, %v", name, result.Title, diags)
		}
	}
}

// A server date filter of {"required": []} is ordinary server data: nothing pins
// it as a Port default, so it is no longer folded to null.
func TestPageFlattenUnconfiguredRequiredListIsKept(t *testing.T) {
	result, diags := flattenPage(context.Background(), map[string]any{
		"identifier": "example", "type": "dashboard",
		"pageDateFilter": map[string]any{"required": []any{}},
	}, pageModel{PageDateFilter: types.StringNull()})
	if diags.HasError() || result.PageDateFilter.ValueString() != `{"required":[]}` {
		t.Fatalf("server date filter must be reported as returned: %#v, %v", result.PageDateFilter, diags)
	}
}

func TestPageFlattenImportVolatilePlacement(t *testing.T) {
	data := map[string]any{
		"identifier": "example", "type": "dashboard", "after": "other-page", "parent": "folder", "sidebar": "catalog",
	}
	result, diags := flattenPage(context.Background(), data, pageModel{})
	if diags.HasError() || !result.After.IsNull() || !result.Parent.IsNull() || !result.Sidebar.IsNull() {
		t.Fatalf("resource must not adopt server-assigned placement: %#v, %v", result, diags)
	}
	configured := pageModel{After: types.StringValue("configured"), Parent: types.StringValue("configured")}
	result, diags = flattenPage(context.Background(), data, configured)
	if diags.HasError() || result.After.ValueString() != "other-page" || result.Parent.ValueString() != "folder" || !result.Sidebar.IsNull() {
		t.Fatalf("configured placement must take the server value: %#v, %v", result, diags)
	}
	read, diags := flattenPageDataSource(context.Background(), data, pageModel{})
	if diags.HasError() || read.After.ValueString() != "other-page" || read.Parent.ValueString() != "folder" || read.Sidebar.ValueString() != "catalog" {
		t.Fatalf("data source must expose placement: %#v, %v", read, diags)
	}
}

func TestPageDeferredDateFilterAbsent(t *testing.T) {
	if _, ok := pageResourceSchema().Attributes["display_page_date_filter"]; ok {
		t.Fatal("deferred date-filter visibility must not be configurable")
	}
	if _, ok := pageDataSourceSchema().Attributes["display_page_date_filter"]; ok {
		t.Fatal("deferred date-filter visibility must not be exposed by the data source")
	}
	body, diags := expandPage(context.Background(), pageModel{})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if _, ok := body["displayPageDateFilter"]; ok {
		t.Fatal("deferred date-filter visibility must not be sent")
	}
}
