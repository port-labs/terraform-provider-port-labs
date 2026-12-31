// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPageExpandAndFlattenJSON(t *testing.T) {
	ctx := context.Background()
	widgets, diags := types.ListValueFrom(ctx, types.StringType, []string{`{"id":"one","count":1.0}`})
	if diags.HasError() {
		t.Fatal(diags)
	}
	prior := pageModel{Identifier: types.StringValue("page"), Type: types.StringValue("dashboard"), Widgets: widgets}
	body, diags := expandPage(ctx, prior)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if _, ok := body["force"]; ok {
		t.Fatal("provider-only force must not be sent")
	}
	result, diags := flattenPage(ctx, map[string]any{
		"identifier": "page", "type": "dashboard", "widgets": []any{map[string]any{"count": 1, "id": "one"}},
	}, prior)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if !result.Widgets.Equal(widgets) {
		t.Fatalf("semantically equal JSON should retain configured representation: %v", result.Widgets)
	}
	if !result.Owner.IsNull() || !result.CreatedAt.IsNull() {
		t.Fatal("missing audit values must be known null")
	}
}

func TestPageFlattenImportedEmptyList(t *testing.T) {
	result, diags := flattenPage(context.Background(), map[string]any{
		"identifier": "page", "type": "dashboard", "widgets": []any{},
	}, pageModel{})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if !result.Widgets.IsNull() {
		t.Fatalf("unconfigured empty widgets should normalize to null: %v", result.Widgets)
	}
}
