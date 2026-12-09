package integration

import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
)

const (
	configCannotBeSetOnCreationSummary = "config cannot be set on creation"
	configCannotBeSetOnCreationDetail  = "Integrations receive default mappings during provisioning unless " +
		"`create_port_resources_origin` is `Empty`. Create without `config`, or set `create_port_resources_origin = \"Empty\"` " +
		"to supply a mapping on the first apply. When default resources are created (`Port` or omitted origin), add " +
		"`config` on a subsequent apply to override the defaults."
)

func appendConfigOnCreateDiagnostics(plan *IntegrationModel, diags *diag.Diagnostics) {
	if plan.Config.IsNull() || plan.Config.IsUnknown() {
		return
	}
	if isCreatePortResourcesOriginEmpty(plan.CreatePortResourcesOrigin) {
		return
	}
	diags.AddError(configCannotBeSetOnCreationSummary, configCannotBeSetOnCreationDetail)
}

func isCreatePortResourcesOriginEmpty(origin types.String) bool {
	return !origin.IsNull() && !origin.IsUnknown() &&
		origin.ValueString() == consts.CreatePortResourcesOriginEmpty
}