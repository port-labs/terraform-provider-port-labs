// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// The tombstone makes no API call, so these steps need no Port credentials and no PreCheck that could skip them.
var systemBlueprintAccError = regexp.MustCompile(`(?s)port_system_blueprint was removed in 3\.0\.0.*port_blueprint_extension.*guides/3\.0-upgrade`)

const systemBlueprintAccFullConfig = `
provider "port" {}

resource "port_system_blueprint" "example" {
  identifier = "_user"

  properties = {
    string_props = {
      department = {
        title = "Department"
      }
    }
  }

  include_in_global_search = true
}
`

func TestAccPortSystemBlueprint_basic(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// A 2.x configuration validates and then fails at apply with the migration error.
				Config:      systemBlueprintAccFullConfig,
				ExpectError: systemBlueprintAccError,
			},
			{
				Config: `
provider "port" {}

resource "port_system_blueprint" "example" {
  identifier = "_user"
}
`,
				ExpectError: systemBlueprintAccError,
			},
			{
				Config:        systemBlueprintAccFullConfig,
				ResourceName:  "port_system_blueprint.example",
				ImportState:   true,
				ImportStateId: "_user",
				ExpectError:   systemBlueprintAccError,
			},
			{
				// 2.x had no data source, and 3.0.0 adds none.
				Config: `
provider "port" {}

data "port_system_blueprint" "example" {
  identifier = "_user"
}
`,
				ExpectError: regexp.MustCompile(`(?i)(invalid data source|unsupported data source|does not support data source)`),
			},
		},
	})
}
