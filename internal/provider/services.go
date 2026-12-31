// SPDX-License-Identifier: MPL-2.0

// Package provider assembles the Port provider: it imports every service
// package so each one registers its resources, data sources and list
// resources with the framework package, and exposes the provider constructor.
package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/provider"

	"github.com/port-experimental/port_labs_tf_provider/internal/framework"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/actions"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/ai"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/catalog"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/integrations"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/organization"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/pages"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/scorecards"
	_ "github.com/port-experimental/port_labs_tf_provider/internal/service/workflows"
)

// New returns the provider factory with every service package registered.
func New(version string) func() provider.Provider {
	return framework.New(version)
}
