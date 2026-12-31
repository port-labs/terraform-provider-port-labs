// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type blueprintIdentifier struct{}

func BlueprintIdentifier() validator.String {
	return blueprintIdentifier{}
}

func (blueprintIdentifier) Description(_ context.Context) string {
	return "must be a valid Port blueprint identifier (max 100 characters)"
}

func (blueprintIdentifier) MarkdownDescription(_ context.Context) string {
	return "Must be a valid Port blueprint identifier (max 100 characters). Must not be `.` or `..`."
}

func (blueprintIdentifier) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if value == "." || value == ".." {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid blueprint identifier", "identifier cannot be `.` or `..`")
		return
	}
	if len(value) == 0 || len(value) > 100 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid blueprint identifier", "identifier must be between 1 and 100 characters")
		return
	}
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("@_.+:\\/-", r) {
			continue
		}
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid blueprint identifier", "identifier contains invalid characters for a blueprint")
		return
	}
}
