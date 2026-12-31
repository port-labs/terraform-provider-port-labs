// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type blueprintOwnedIdentifier struct{}

// BlueprintOwnedIdentifier refuses the identifiers port_blueprint must not manage: Port system blueprints, whose
// identifier starts with `_`. The error names the resource that owns them. Grammar and length are checked by
// BlueprintIdentifier.
func BlueprintOwnedIdentifier() validator.String {
	return blueprintOwnedIdentifier{}
}

func (blueprintOwnedIdentifier) Description(_ context.Context) string {
	return "must not start with `_`: system blueprints are managed by other resources"
}

func (v blueprintOwnedIdentifier) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (blueprintOwnedIdentifier) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if !strings.HasPrefix(value, "_") {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "System blueprint identifier",
		fmt.Sprintf("%q is a Port system blueprint. port_blueprint cannot manage it; use %s instead.", value, BlueprintSystemOwner(value)))
}

// BlueprintSystemOwner names the resource that manages a system blueprint (identifier starting with `_`).
func BlueprintSystemOwner(identifier string) string {
	switch identifier {
	case "_team":
		return "port_team to manage teams"
	case "_scorecard", "_rule", "_rule_result":
		return "port_scorecard to manage scorecards"
	default:
		return "port_blueprint_extension to add properties and relations to it"
	}
}
