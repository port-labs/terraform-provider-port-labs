// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Port rejects a dashboard page created without widgets, so every dashboard that an
// acceptance test creates must carry a root widget the provider's own validation accepts.
func TestPageAccDashboardFixtureIsValid(t *testing.T) {
	encoded, err := json.Marshal(testAccDashboardWidget("Fixture widget", "Fixture content"))
	if err != nil {
		t.Fatal(err)
	}
	resp := &validator.StringResponse{}
	pageJSONValidator("widgets").ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(string(encoded))}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("fixture widget rejected by plan-time validation: %v", resp.Diagnostics)
	}
	if !testAccWidgetsContainMarkdown([]any{testAccDashboardWidget("Fixture widget", "Fixture content")}, "Fixture widget", "Fixture content") {
		t.Fatal("nested markdown widget not found in the fixture")
	}
	if !strings.Contains(testAccPageConfig("id", "title"), "widgets = [jsonencode(") {
		t.Fatal("a page created through Terraform must configure widgets")
	}
	if strings.Contains(testAccPageImportedConfig("id", "title"), "widgets") {
		t.Fatal("an imported page must not configure widgets")
	}
}
