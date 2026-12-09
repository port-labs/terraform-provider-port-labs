package integration

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
)

func supportsPortGithubAppInstallationCheck(appType types.String) bool {
	if appType.IsNull() || appType.IsUnknown() {
		return false
	}
	return strings.EqualFold(appType.ValueString(), consts.InstallationAppTypeGithubOcean)
}

func (r *IntegrationResource) refreshPortGithubAppInstallationExists(ctx context.Context, state *IntegrationModel) error {
	if !supportsPortGithubAppInstallationCheck(state.InstallationAppType) {
		state.PortGithubAppInstallationExists = types.BoolNull()
		return nil
	}

	exists, err := r.portClient.GetPortGithubAppInstallationExists(ctx, state.InstallationId.ValueString())
	if err != nil {
		return err
	}
	state.PortGithubAppInstallationExists = types.BoolValue(exists)
	return nil
}