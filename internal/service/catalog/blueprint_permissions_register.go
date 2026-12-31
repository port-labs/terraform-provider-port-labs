// SPDX-License-Identifier: MPL-2.0

package catalog

import "github.com/port-experimental/port_labs_tf_provider/internal/framework"

func init() {
	framework.RegisterResource("port_blueprint_permissions", NewBlueprintPermissionsResource)
	framework.RegisterDataSource("port_blueprint_permissions", NewBlueprintPermissionsDataSource)
}
