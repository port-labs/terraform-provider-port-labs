package system_blueprint

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/port-labs/terraform-provider-port-labs/v2/port/blueprint"
)

func TestValidateAgentSystemBlueprintExtensions_rejectsRegistryProperties(t *testing.T) {
	t.Parallel()

	var resp resource.ValidateConfigResponse
	state := &SystemBlueprintModel{
		Identifier: types.StringValue("_agent"),
		Properties: &blueprint.PropertiesModel{
			StringProps: map[string]blueprint.StringPropModel{
				"harness": {Title: types.StringValue("Harness")},
			},
		},
	}

	validateAgentSystemBlueprintExtensions(&resp, "_agent", state)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected error for protected harness property")
	}
}

func TestValidateAgentSystemBlueprintExtensions_rejectsPlatformCalculations(t *testing.T) {
	t.Parallel()

	var resp resource.ValidateConfigResponse
	state := &SystemBlueprintModel{
		Identifier: types.StringValue("_agent"),
		CalculationProperties: map[string]blueprint.CalculationPropertyModel{
			"normalized_version": {
				Calculation: types.StringValue(".properties.version"),
				Type:        types.StringValue("string"),
			},
		},
	}

	validateAgentSystemBlueprintExtensions(&resp, "_agent", state)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected error for protected normalized_version calculation property")
	}
}

func TestValidateAgentSystemBlueprintExtensions_allowsCustomExtensions(t *testing.T) {
	t.Parallel()

	var resp resource.ValidateConfigResponse
	state := &SystemBlueprintModel{
		Identifier: types.StringValue("_agent"),
		Properties: &blueprint.PropertiesModel{
			StringProps: map[string]blueprint.StringPropModel{
				"cost_center": {Title: types.StringValue("Cost center")},
			},
		},
	}

	validateAgentSystemBlueprintExtensions(&resp, "_agent", state)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected errors: %v", resp.Diagnostics.Errors())
	}
}

func TestAgentHarnessProvidersDoc_includesGithubAndLitellm(t *testing.T) {
	t.Parallel()

	doc := agentHarnessProvidersDoc()
	for _, provider := range []string{"github", "litellm"} {
		if !strings.Contains(doc, provider) {
			t.Fatalf("expected harness providers doc to include %q, got %q", provider, doc)
		}
	}
}

func TestValidateAgentSystemBlueprintExtensions_ignoresOtherBlueprints(t *testing.T) {
	t.Parallel()

	var resp resource.ValidateConfigResponse
	state := &SystemBlueprintModel{
		Identifier: types.StringValue("_user"),
		Properties: &blueprint.PropertiesModel{
			StringProps: map[string]blueprint.StringPropModel{
				"harness": {Title: types.StringValue("Harness")},
			},
		},
	}

	validateAgentSystemBlueprintExtensions(&resp, "_user", state)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected errors: %v", resp.Diagnostics.Errors())
	}
}