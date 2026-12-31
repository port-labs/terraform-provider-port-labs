// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// aggregationPropertiesKeyPattern is the grammar of an aggregation property key (port-api section 7).
var aggregationPropertiesKeyPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\-]+$`)

// AggregationPropertiesBlueprintIdentifier validates the blueprint identifiers of port_aggregation_properties:
// 1 to 100 characters, each a letter, a digit or one of `@_.+:\/-`, and not `.` or `..`. Port's pattern uses a
// lookahead for the `.` exclusion, which Go cannot express, so the rule is spelled out here. Length is counted
// in characters, not bytes.
type AggregationPropertiesBlueprintIdentifier struct{}

func (AggregationPropertiesBlueprintIdentifier) Description(_ context.Context) string {
	return "must be 1 to 100 characters from letters, digits, and @_.+:\\/-, and must not be . or .."
}

func (v AggregationPropertiesBlueprintIdentifier) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString implements validator.String. Null and unknown values pass.
func (AggregationPropertiesBlueprintIdentifier) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := AggregationPropertiesCheckBlueprintIdentifier(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid blueprint identifier", err.Error())
	}
}

// AggregationPropertiesCheckBlueprintIdentifier returns nil when value is a valid blueprint identifier.
func AggregationPropertiesCheckBlueprintIdentifier(value string) error {
	if value == "." || value == ".." {
		return fmt.Errorf("a blueprint identifier must not be %q", value)
	}
	if n := utf8.RuneCountInString(value); n < 1 || n > 100 {
		return fmt.Errorf("a blueprint identifier must be 1 to 100 characters, got %d", n)
	}
	for _, r := range value {
		if unicode.IsLetter(r) || (r >= '0' && r <= '9') || strings.ContainsRune("@_.+:\\/-", r) {
			continue
		}
		return fmt.Errorf("a blueprint identifier may contain only letters, digits, and @_.+:\\/-, got %q", string(r))
	}
	return nil
}

// AggregationPropertiesKey validates the key of an aggregation property: 1 to 100 characters from letters,
// digits, and `@_=-`.
type AggregationPropertiesKey struct{}

func (AggregationPropertiesKey) Description(_ context.Context) string {
	return "must be 1 to 100 characters from letters, digits, and @_=-"
}

func (v AggregationPropertiesKey) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString implements validator.String. Null and unknown values pass.
func (AggregationPropertiesKey) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	key := req.ConfigValue.ValueString()
	if n := utf8.RuneCountInString(key); n < 1 || n > 100 || !aggregationPropertiesKeyPattern.MatchString(key) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid aggregation property key",
			fmt.Sprintf("an aggregation property key must be 1 to 100 characters from letters, digits, and @_=-, got %q", key))
	}
}

// AggregationPropertiesJSONObject validates that a string is a JSON object: arrays, scalars and null are
// rejected.
type AggregationPropertiesJSONObject struct{}

func (AggregationPropertiesJSONObject) Description(_ context.Context) string {
	return "must be a JSON object"
}

func (v AggregationPropertiesJSONObject) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString implements validator.String. Null and unknown values pass.
func (AggregationPropertiesJSONObject) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	var decoded any
	if err := json.Unmarshal([]byte(req.ConfigValue.ValueString()), &decoded); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON", fmt.Sprintf("the value must be a JSON object: %s", err))
		return
	}
	if _, ok := decoded.(map[string]any); !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON object", "the value must be a JSON object, not an array, a scalar or null")
	}
}

// AggregationPropertiesTrue validates that a boolean is true when it is set: the attribute selects a method
// by being true, so false would select nothing.
type AggregationPropertiesTrue struct{}

func (AggregationPropertiesTrue) Description(_ context.Context) string {
	return "must be true when set"
}

func (v AggregationPropertiesTrue) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateBool implements validator.Bool. Null and unknown values pass.
func (AggregationPropertiesTrue) ValidateBool(_ context.Context, req validator.BoolRequest, resp *validator.BoolResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !req.ConfigValue.ValueBool() {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid method selection",
			"set count_entities = true to select this method, or choose another method")
	}
}
