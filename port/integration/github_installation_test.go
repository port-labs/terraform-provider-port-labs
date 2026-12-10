package integration

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
	"github.com/stretchr/testify/assert"
)

func TestSupportsPortGithubAppInstallationCheck(t *testing.T) {
	t.Run("github-ocean", func(t *testing.T) {
		assert.True(t, supportsPortGithubAppInstallationCheck(types.StringValue(consts.InstallationAppTypeGithubOcean)))
	})
	t.Run("case insensitive", func(t *testing.T) {
		assert.True(t, supportsPortGithubAppInstallationCheck(types.StringValue("GitHub-Ocean")))
	})
	t.Run("other integration type", func(t *testing.T) {
		assert.False(t, supportsPortGithubAppInstallationCheck(types.StringValue("gitlab")))
	})
	t.Run("unset", func(t *testing.T) {
		assert.False(t, supportsPortGithubAppInstallationCheck(types.StringNull()))
	})
}