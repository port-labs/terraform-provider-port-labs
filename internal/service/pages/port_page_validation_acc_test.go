// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

func TestAccPortPage_remainingValidation(t *testing.T) {
	tests := []struct {
		name       string
		identifier func(string) string
		pageType   string
		attributes string
		want       string
	}{
		{
			name:       "identifier_invalid_character",
			identifier: func(id string) string { return id + "!" },
			want:       "Invalid page identifier",
		},
		{
			name:       "blueprint_invalid_identifier",
			attributes: `blueprint = ".."`,
			want:       "Invalid blueprint identifier",
		},
		{
			name:     "type_empty",
			pageType: `""`,
			want:     "value must be one of",
		},
		{
			name:       "visibility_empty",
			attributes: `visibility = ""`,
			want:       "value must be one of",
		},
		{
			name:       "section_invalid",
			attributes: `section = "unknown"`,
			want:       "value must be one of",
		},
		{
			name:       "widgets_null_item_after_widget",
			attributes: `widgets = [jsonencode({type = "markdown", title = "Example"}), null]`,
			want:       "Null List Value",
		},
		{
			name:       "required_query_params_null_item",
			attributes: `required_query_params = ["tenant", null]`,
			want:       "Null List Value",
		},
		{
			name:       "page_filters_null_item",
			attributes: `page_filters = [null]`,
			want:       "Null List Value",
		},
		{
			name:       "page_filter_presets_null_item",
			attributes: `page_filter_presets = [null]`,
			want:       "Null List Value",
		},
		{
			name:       "page_filter_malformed_json",
			attributes: `page_filters = ["{"]`,
			want:       "Invalid page JSON",
		},
		{
			name:       "page_filter_preset_malformed_json",
			attributes: `page_filter_presets = ["{"]`,
			want:       "Invalid page JSON",
		},
		{
			name:       "date_filter_malformed_json",
			attributes: `page_date_filter = "{"`,
			want:       "Invalid page JSON",
		},
		{
			name:       "page_filter_without_query_refused",
			attributes: `page_filters = [jsonencode({identifier = "filter", title = "Filter"})]`,
			want:       "Page filters are not supported",
		},
		{
			name:       "page_filter_with_query_refused",
			attributes: `page_filters = [jsonencode({identifier = "filter", title = "Filter", query = {combinator = "and", rules = []}})]`,
			want:       "Page filters are not supported",
		},
		{
			name:       "page_filter_preset_nested_query_refused",
			attributes: `page_filter_presets = [jsonencode({identifier = "preset", title = "Preset", filters = [{identifier = "filter", title = "Filter", query = {combinator = "and", rules = []}}]})]`,
			want:       "Page filters are not supported",
		},
		{
			name:       "page_filter_preset_missing_required_fields",
			attributes: `page_filter_presets = [jsonencode({})]`,
			want:       "Invalid page JSON",
		},
		{
			name:       "widget_unknown_key",
			attributes: `widgets = [jsonencode({type = "markdown", title = "Example", unexpected = true})]`,
			want:       `unknown property "unexpected"`,
		},
		{
			name:       "deprecated_line_chart",
			attributes: `widgets = [jsonencode({type = "line-chart"})]`,
			want:       "line-chart is deprecated; use multi-line-chart",
		},
		{
			name:       "date_filter_missing_range",
			attributes: `page_date_filter = jsonencode({})`,
			want:       "Invalid page JSON",
		},
		{
			name:       "date_filter_unknown_range_type",
			attributes: `page_date_filter = jsonencode({range = {type = "unknown"}})`,
			want:       "Invalid page JSON",
		},
		{
			name:       "date_filter_fixed_missing_bounds",
			attributes: `page_date_filter = jsonencode({range = {type = "fixed"}})`,
			want:       "Invalid page JSON",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := acctest.RandomWithPrefix("tf-acc-page-validation")
			if tt.identifier != nil {
				id = tt.identifier(id)
			}
			pageType := tt.pageType
			if pageType == "" {
				pageType = `"dashboard"`
			}
			config := fmt.Sprintf(`
provider "port" {}
resource "port_page" "test" {
  identifier = %q
  type = %s
  %s
}
`, id, pageType, tt.attributes)
			resource.ParallelTest(t, resource.TestCase{
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
				ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
				CheckDestroy:             testAccCheckPageDestroy,
				Steps: []resource.TestStep{{
					Config:      config,
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(regexp.QuoteMeta(tt.want)),
				}},
			})
		})
	}
}
