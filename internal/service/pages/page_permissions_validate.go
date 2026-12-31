// SPDX-License-Identifier: MPL-2.0

package pages

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// pagePermissionsIdentifierPattern is the grammar of a Port page identifier in RE2 form: the spec's
// character class plus the complete system tokens (each followed by a word boundary, except $home).
// RE2 has no lookahead, so the empty string, "." and ".." are rejected separately.
var pagePermissionsIdentifierPattern = regexp.MustCompile(`^(?:[A-Za-z0-9@_.:/=-]|\$team\b|\$users\b|\$user\b|\$AuditLog\b|\$run\b|\$RunsHistory\b|\$home)+$`)

// validPagePermissionsIdentifier reports whether value is a page identifier Port accepts.
func validPagePermissionsIdentifier(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	return pagePermissionsIdentifierPattern.MatchString(value)
}

// pagePermissionsIdentifierValidator validates page_identifier at plan time. Null and unknown values pass.
type pagePermissionsIdentifierValidator struct{}

var _ validator.String = pagePermissionsIdentifierValidator{}

func (pagePermissionsIdentifierValidator) Description(context.Context) string {
	return "must be a Port page identifier: letters, digits and @_.:/=- or the system tokens $team, $users, $user, $AuditLog, $run, $RunsHistory and $home, and not empty, . or .."
}

func (v pagePermissionsIdentifierValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (pagePermissionsIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !validPagePermissionsIdentifier(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid page identifier",
			"A page identifier must not be empty, . or .., and may contain only letters, digits and the characters @ _ . : / = - and the complete tokens $team, $users, $user, $AuditLog, $run, $RunsHistory and $home. Got: "+req.ConfigValue.ValueString(),
		)
	}
}
