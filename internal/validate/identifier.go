// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// actionIdentifierPattern is the Port action identifier body (port-api §7) without lookahead.
var actionIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:=-]+$`)

// ActionIdentifier validates Port action identifiers.
type ActionIdentifier struct{}

func (ActionIdentifier) Description(_ context.Context) string {
	return "must match the Port action identifier pattern"
}

func (ActionIdentifier) MarkdownDescription(_ context.Context) string {
	return "must match the Port action identifier pattern (port-api §7)"
}

// ValidateString implements validator.String.
func (v ActionIdentifier) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	id := req.ConfigValue.ValueString()
	if !ValidActionIdentifier(id) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid action identifier",
			"action_identifier must match Port action grammar and must not be '.' or '..'",
		)
	}
}

// ValidActionIdentifier returns true when identifier matches Port grammar.
func ValidActionIdentifier(identifier string) bool {
	if identifier == "." || identifier == ".." {
		return false
	}
	return actionIdentifierPattern.MatchString(identifier)
}
