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
					"Port maps harness, runtime, triggers, lifecycle_stage, and provider_version from the agent registry. "+
					"Use additional property keys to extend the blueprint.", key, agentSystemBlueprintIdentifier),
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