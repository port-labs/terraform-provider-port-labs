// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var blueprintPermissionsKeyPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)

const blueprintPermissionsKeyMaxLength = 100

type blueprintPermissionsKey struct{}

// BlueprintPermissionsKey validates a property or relation key of the permissions maps (port-api section 7):
// `^[A-Za-z0-9@_=\-]+$`, at most 100 characters. A key starting with `$` names `update_metadata_properties`.
func BlueprintPermissionsKey() validator.String {
	return blueprintPermissionsKey{}
}

func (blueprintPermissionsKey) Description(_ context.Context) string {
	return "must match `^[A-Za-z0-9@_=\\-]+$` and be at most 100 characters"
}

func (blueprintPermissionsKey) MarkdownDescription(ctx context.Context) string {
	return "Must match `^[A-Za-z0-9@_=\\-]+$` and be at most 100 characters."
}

func (blueprintPermissionsKey) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := ValidateBlueprintPermissionsKey(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid permissions key", err.Error())
	}
}

// ValidateBlueprintPermissionsKey reports why a key is not a valid property or relation key.
func ValidateBlueprintPermissionsKey(key string) error {
	if strings.HasPrefix(key, "$") {
		return fmt.Errorf("key %q starts with `$`: metadata keys (`$icon`, `$title`, `$team`, `$identifier`) belong in `update_metadata_properties`", key)
	}
	if utf8.RuneCountInString(key) > blueprintPermissionsKeyMaxLength {
		return fmt.Errorf("key is longer than %d characters", blueprintPermissionsKeyMaxLength)
	}
	if !blueprintPermissionsKeyPattern.MatchString(key) {
		return fmt.Errorf("key %q must match `^[A-Za-z0-9@_=\\-]+$` (letters, digits and `@`, `_`, `=`, `-`) and be at most %d characters",
			key, blueprintPermissionsKeyMaxLength)
	}
	return nil
}

var blueprintPermissionsImportPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/-]{1,100}$`)

// ValidateBlueprintPermissionsImportID reports why an import ID is not a blueprint identifier.
func ValidateBlueprintPermissionsImportID(id string) error {
	if id == "." || id == ".." || !blueprintPermissionsImportPattern.MatchString(id) {
		return fmt.Errorf("expected the blueprint identifier (1 to 100 characters, letters, digits and `@_.+:\\/-`, not `.` or `..`), got %q", id)
	}
	return nil
}
