package system_blueprint

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/port-labs/terraform-provider-port-labs/v2/port/blueprint"
)

const agentSystemBlueprintIdentifier = "_agent"

// Registry and platform calculation fields on the Software Factory `_agent`
// system blueprint (Port factory agent blueprint). They are defined and
// populated by Port; Terraform can extend the blueprint with other properties
// but must not redefine these keys.
var agentRegistryPropertyKeys = map[string]struct{}{
	"provider_version": {},
	"harness":          {},
	"runtime":          {},
	"triggers":         {},
	"lifecycle_stage":  {},
}

var agentPlatformCalculationPropertyKeys = map[string]struct{}{
	"normalized_status":  {},
	"normalized_version": {},
}

// agentRegistryHarnessProviders documents agent provider values Port maps onto
// registry-backed `harness` for `_agent` entities (factory-consts AGENT_PROVIDERS).
// Port PR #27195 adds GitHub CI and LiteLLM agents to system mappings.
var agentRegistryHarnessProviders = []string{
	"github",
	"litellm",
}

func collectPropertyKeys(props *blueprint.PropertiesModel) []string {
	if props == nil {
		return nil
	}
	var keys []string
	for k := range props.StringProps {
		keys = append(keys, k)
	}
	for k := range props.NumberProps {
		keys = append(keys, k)
	}
	for k := range props.BooleanProps {
		keys = append(keys, k)
	}
	for k := range props.ObjectProps {
		keys = append(keys, k)
	}
	for k := range props.ArrayProps {
		keys = append(keys, k)
	}
	return keys
}

func validateAgentSystemBlueprintExtensions(resp *resource.ValidateConfigResponse, identifier string, state *SystemBlueprintModel) {
	if identifier != agentSystemBlueprintIdentifier {
		return
	}

	for _, key := range collectPropertyKeys(state.Properties) {
		if _, protected := agentRegistryPropertyKeys[key]; protected {
			resp.Diagnostics.AddAttributeError(
				path.Root("properties"),
				"Protected _agent registry property",
				fmt.Sprintf("Property %q is a Software Factory agent registry field on blueprint %q and cannot be defined in Terraform. "+
					"Port maps harness (agent provider values such as %s), runtime, triggers, lifecycle_stage, and provider_version from the agent registry. "+
					"Use additional property keys to extend the blueprint.", key, agentSystemBlueprintIdentifier, agentHarnessProvidersDoc()),
			)
		}
	}

	if state.CalculationProperties != nil {
		for key := range state.CalculationProperties {
			if _, protected := agentPlatformCalculationPropertyKeys[key]; protected {
				resp.Diagnostics.AddAttributeError(
					path.Root("calculation_properties"),
					"Protected _agent calculation property",
					fmt.Sprintf("Calculation property %q is platform-managed on blueprint %q and cannot be defined in Terraform. "+
						"Port maintains normalized_status and normalized_version.", key, agentSystemBlueprintIdentifier),
				)
			}
		}
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func agentRegistryPropertyKeysDoc() string {
	return strings.Join(sortedKeys(agentRegistryPropertyKeys), ", ")
}

func agentHarnessProvidersDoc() string {
	providers := make([]string, len(agentRegistryHarnessProviders))
	copy(providers, agentRegistryHarnessProviders)
	sort.Strings(providers)
	return strings.Join(providers, ", ")
}

func agentSystemBlueprintSchemaDoc() string {
	return "Software Factory blueprint `" + agentSystemBlueprintIdentifier + "` includes platform-managed agent registry fields (" +
		agentRegistryPropertyKeysDoc() + ") and calculation properties `normalized_status` and `normalized_version`. " +
		"Do not redefine those keys in `properties` or `calculation_properties`; read them on `_agent` entities after Port maps registry data. " +
		"Port system mappings include agent providers " + agentHarnessProvidersDoc() + " on registry-backed `harness`. " +
		"For `github` agents registered from GitHub CI workflows, Port sets `runtime` to `GitHub Actions` when the workflow path is under `.github/workflows/`."
}