package integration

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
	"github.com/stretchr/testify/assert"
)

func TestValidatePlanRules_ConfigOnCreate(t *testing.T) {
	plan := &IntegrationModel{
		InstallationType: types.StringValue(consts.InstallationTypeSaas),
		Config:           types.StringValue(`{"resources":[]}`),
	}

	diags := diag.Diagnostics{}
	validatePlanRules(plan, nil, true, &diags)
	assert.True(t, diags.HasError())
}

func TestValidatePlanRules_ConfigOnCreateWithEmptyOrigin(t *testing.T) {
	plan := &IntegrationModel{
		InstallationType:          types.StringValue(consts.InstallationTypeOnPrem),
		CreatePortResourcesOrigin: types.StringValue(consts.CreatePortResourcesOriginEmpty),
		Config:                    types.StringValue(`{"resources":[{"kind":"repo"}]}`),
	}

	diags := diag.Diagnostics{}
	validatePlanRules(plan, nil, true, &diags)
	assert.False(t, diags.HasError())
}

func TestValidatePlanRules_SaasOAuth2CreateRejected(t *testing.T) {
	plan := &IntegrationModel{
		InstallationId:   types.StringValue("github-oauth"),
		InstallationType: types.StringValue(consts.InstallationTypeSaasOAuth2),
	}

	diags := diag.Diagnostics{}
	validatePlanRules(plan, nil, true, &diags)
	assert.True(t, diags.HasError())
	assert.Contains(t, diags.Errors()[0].Summary(), "SaasOAuth2 integrations cannot be created")
}

func TestValidatePlanRules_CreatePortResourcesOriginImmutable(t *testing.T) {
	state := &IntegrationModel{
		CreatePortResourcesOrigin: types.StringValue(consts.CreatePortResourcesOriginEmpty),
	}
	plan := &IntegrationModel{
		CreatePortResourcesOrigin: types.StringValue(consts.CreatePortResourcesOriginPort),
	}

	diags := diag.Diagnostics{}
	validatePlanRules(plan, state, false, &diags)
	assert.True(t, diags.HasError())
}

func TestValidatePlanRules_CreatePortResourcesOriginUnchanged(t *testing.T) {
	state := &IntegrationModel{
		CreatePortResourcesOrigin: types.StringValue(consts.CreatePortResourcesOriginEmpty),
	}
	plan := &IntegrationModel{
		CreatePortResourcesOrigin: types.StringValue(consts.CreatePortResourcesOriginEmpty),
	}

	diags := diag.Diagnostics{}
	validatePlanRules(plan, state, false, &diags)
	assert.False(t, diags.HasError())
}

func TestValidatePlanRules_ChangelogDestinationRemoval(t *testing.T) {
	state := &IntegrationModel{
		WebhookChangelogDestination: types.ObjectValueMust(webhookChangelogDestinationType, map[string]attr.Value{
			"url":   types.StringValue("https://example.com"),
			"agent": types.BoolValue(false),
		}),
	}
	plan := &IntegrationModel{
		WebhookChangelogDestination: types.ObjectNull(webhookChangelogDestinationType),
	}

	diags := diag.Diagnostics{}
	validatePlanRules(plan, state, false, &diags)
	assert.True(t, diags.HasError())
}
