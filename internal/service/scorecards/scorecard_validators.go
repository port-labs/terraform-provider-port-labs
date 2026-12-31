// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// Grammars of the pinned Port spec. The blueprint, scorecard and rule identifiers each have their own character set.
// Go has no lookahead, so "." and ".." are refused in code.
var (
	scorecardBlueprintPattern  = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/-]+$`)
	scorecardIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/='-]+$`)
	scorecardKeyPattern        = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)
)

const scorecardBlueprintRule = "Use 1 to 100 characters: letters, digits, backslash and `@_.+:/-`. It cannot be `.` or `..`."
const scorecardIdentifierRule = "Use 1 to 100 characters: letters, digits, backslash and `@_.+:/='-`. It cannot be `.` or `..`."
const scorecardRuleIdentifierRule = "Identifier of the rule. Use at most 100 characters: letters, digits, backslash and `@_=-`. Rule identifiers must be unique within the scorecard."
const scorecardPropertiesRule = "Keys use letters, digits, backslash and `@_=-`."
const scorecardRelationsRule = "Keys use letters, digits, backslash and `@_=-`, or are `$team`, and the key `group` is managed by Port and cannot be set. Each value is a target identifier, a list of target identifiers or null."
const scorecardRuleRelationsRule = "Keys use letters, digits, backslash and `@_=-`, or are `$team`, and the key `scorecard` is managed by Port and cannot be set. Each value is a target identifier, a list of target identifiers or null."

type scorecardBlueprintValidator struct{}

func (scorecardBlueprintValidator) Description(context.Context) string { return scorecardBlueprintRule }
func (scorecardBlueprintValidator) MarkdownDescription(context.Context) string {
	return scorecardBlueprintRule
}
func (scorecardBlueprintValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !scorecardValidBlueprint(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid blueprint identifier", scorecardBlueprintRule)
	}
}

func scorecardValidBlueprint(value string) bool {
	n := utf8.RuneCountInString(value)
	if n < 1 || n > 100 || value == "." || value == ".." {
		return false
	}
	return scorecardBlueprintPattern.MatchString(value)
}

type scorecardIdentifierValidator struct{}

func (scorecardIdentifierValidator) Description(context.Context) string {
	return scorecardIdentifierRule
}
func (scorecardIdentifierValidator) MarkdownDescription(context.Context) string {
	return scorecardIdentifierRule
}
func (scorecardIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !scorecardValidIdentifier(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid scorecard identifier", scorecardIdentifierRule)
	}
}

func scorecardValidIdentifier(value string) bool {
	n := utf8.RuneCountInString(value)
	if n < 1 || n > 100 || value == "." || value == ".." {
		return false
	}
	return scorecardIdentifierPattern.MatchString(value)
}

type scorecardRuleIdentifierValidator struct{}

func (scorecardRuleIdentifierValidator) Description(context.Context) string {
	return scorecardRuleIdentifierRule
}
func (scorecardRuleIdentifierValidator) MarkdownDescription(context.Context) string {
	return scorecardRuleIdentifierRule
}
func (scorecardRuleIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if n := utf8.RuneCountInString(value); n < 1 || n > 100 || !scorecardKeyPattern.MatchString(value) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid rule identifier", scorecardRuleIdentifierRule)
	}
}

// scorecardCustomFieldsValidator checks the JSON object of custom properties or relations of a scorecard or a rule.
// Relations also accept the $team key; reserved is the relation Port manages and the provider never sends.
type scorecardCustomFieldsValidator struct {
	relations bool
	reserved  string
}

func (v scorecardCustomFieldsValidator) Description(context.Context) string {
	return scorecardCustomFieldsRule(v.relations, v.reserved)
}
func (v scorecardCustomFieldsValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v scorecardCustomFieldsValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := scorecardValidateCustomFields(req.ConfigValue.ValueString(), v.relations, v.reserved); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid custom fields", err.Error())
	}
}

func scorecardCustomFieldsRule(relations bool, reserved string) string {
	switch {
	case !relations:
		return scorecardPropertiesRule
	case reserved == "scorecard":
		return scorecardRuleRelationsRule
	default:
		return scorecardRelationsRule
	}
}

func scorecardValidateCustomFields(raw string, relations bool, reserved string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil || fields == nil {
		return fmt.Errorf("must be a JSON object")
	}
	for key, value := range fields {
		if relations && key == reserved {
			return fmt.Errorf("the key %q is managed by Port and cannot be set", key)
		}
		if !scorecardKeyPattern.MatchString(key) && (!relations || key != "$team") {
			return fmt.Errorf("the key %q is not allowed: use letters, digits, backslash and @_=-", key)
		}
		if !relations {
			continue
		}
		var target any
		if err := json.Unmarshal(value, &target); err != nil {
			return fmt.Errorf("the value of %q is not valid JSON", key)
		}
		switch typed := target.(type) {
		case nil, string:
		case []any:
			for _, item := range typed {
				if _, ok := item.(string); !ok {
					return fmt.Errorf("the value of %q must be a string, a list of strings or null", key)
				}
			}
		default:
			return fmt.Errorf("the value of %q must be a string, a list of strings or null", key)
		}
	}
	return nil
}

const scorecardConditionsRule = "Conditions are JSON objects with exactly one of `property` or `relation` and an `operator`. A comparison uses `=`, `!=`, `>`, `<`, `>=`, `<=`, `contains`, `doesNotContains`, `beginsWith`, `doesNotBeginsWith`, `endsWith` or `doesNotEndsWith` with a string, number, boolean or list of strings as `value`. `containsAny` and `in` take a list of strings. `isEmpty` and `isNotEmpty` take no value and an optional boolean `not`. A property can use `between`, `notBetween` or `=` with a date range `{from, to}` in RFC3339 format or a `{preset}` of `today`, `tomorrow`, `yesterday`, `lastWeek`, `last2Weeks`, `lastMonth`, `last3Months`, `last6Months` or `last12Months`. Each condition is a JSON document: use jsonencode() to build it."

type scorecardConditionsValidator struct{}

func (scorecardConditionsValidator) Description(context.Context) string {
	return scorecardConditionsRule
}
func (scorecardConditionsValidator) MarkdownDescription(context.Context) string {
	return scorecardConditionsRule
}
func (scorecardConditionsValidator) ValidateList(ctx context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for i, element := range req.ConfigValue.Elements() {
		raw, known := scorecardKnownString(ctx, element)
		if !known {
			continue
		}
		if err := scorecardValidateCondition(raw); err != nil {
			resp.Diagnostics.AddAttributeError(req.Path.AtListIndex(i), "Invalid condition", err.Error())
		}
	}
}

// scorecardKnownString returns the string of a known, non-null string-like value.
func scorecardKnownString(ctx context.Context, value attr.Value) (string, bool) {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return "", false
	}
	valuable, ok := value.(basetypes.StringValuable)
	if !ok {
		return "", false
	}
	str, diags := valuable.ToStringValue(ctx)
	if diags.HasError() || str.IsNull() || str.IsUnknown() {
		return "", false
	}
	return str.ValueString(), true
}

var scorecardComparisonOperators = []string{"=", "!=", ">", "<", ">=", "<=", "contains", "doesNotContains", "beginsWith", "doesNotBeginsWith", "endsWith", "doesNotEndsWith"}
var scorecardDatePresets = []string{"today", "tomorrow", "yesterday", "lastWeek", "last2Weeks", "lastMonth", "last3Months", "last6Months", "last12Months"}

func scorecardOneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

// scorecardValidateCondition checks one condition against the variants of the pinned spec.
func scorecardValidateCondition(raw string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &object); err != nil || object == nil {
		return fmt.Errorf("a condition must be a JSON object")
	}
	var operator string
	if err := json.Unmarshal(object["operator"], &operator); err != nil || operator == "" {
		return fmt.Errorf("a condition needs an operator string")
	}
	targets := 0
	target := ""
	for _, key := range []string{"property", "relation"} {
		value, present := object[key]
		if !present {
			continue
		}
		var name string
		if err := json.Unmarshal(value, &name); err != nil || name == "" {
			return fmt.Errorf("%s must be a non-empty string", key)
		}
		targets++
		target = key
	}
	if targets != 1 {
		return fmt.Errorf("a condition needs exactly one of property or relation")
	}
	value, hasValue := object["value"]
	allowed := map[string]bool{target: true, "operator": true, "value": hasValue, "not": !hasValue}
	for key := range object {
		if !allowed[key] {
			return fmt.Errorf("the key %q is not allowed for this condition", key)
		}
	}
	if !hasValue {
		if !scorecardOneOf(operator, "isEmpty", "isNotEmpty") {
			return fmt.Errorf("the operator %q needs a value", operator)
		}
		if not, present := object["not"]; present {
			var flag bool
			if err := json.Unmarshal(not, &flag); err != nil {
				return fmt.Errorf("not must be a boolean")
			}
		}
		return nil
	}
	if scorecardOneOf(operator, "isEmpty", "isNotEmpty") {
		return fmt.Errorf("the operator %q takes no value", operator)
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return fmt.Errorf("value is not valid JSON")
	}
	switch typed := decoded.(type) {
	case map[string]any:
		if target != "property" || !scorecardOneOf(operator, "between", "notBetween", "=") {
			return fmt.Errorf("an object value is a date range: use a property with between, notBetween or =")
		}
		return scorecardValidateDateRange(typed)
	case []any:
		for _, item := range typed {
			if _, ok := item.(string); !ok {
				return fmt.Errorf("a list value must contain only strings")
			}
		}
		if !scorecardOneOf(operator, append([]string{"containsAny", "in"}, scorecardComparisonOperators...)...) {
			return fmt.Errorf("the operator %q does not take a list", operator)
		}
		return nil
	case string, bool:
		if !scorecardOneOf(operator, scorecardComparisonOperators...) {
			return fmt.Errorf("the operator %q does not take a single value", operator)
		}
		return nil
	default:
		if _, ok := decoded.(json.Number); ok {
			if !scorecardOneOf(operator, scorecardComparisonOperators...) {
				return fmt.Errorf("the operator %q does not take a number", operator)
			}
			return nil
		}
		return fmt.Errorf("value must be a string, number, boolean, list of strings or date range")
	}
}

func scorecardValidateDateRange(value map[string]any) error {
	if preset, ok := value["preset"]; ok {
		name, isString := preset.(string)
		if len(value) != 1 || !isString || !scorecardOneOf(name, scorecardDatePresets...) {
			return fmt.Errorf("a preset date range is exactly {preset} with one of %s", strings.Join(scorecardDatePresets, ", "))
		}
		return nil
	}
	if len(value) != 2 {
		return fmt.Errorf("a date range is exactly {from, to} in RFC3339 format, or {preset}")
	}
	for _, key := range []string{"from", "to"} {
		text, ok := value[key].(string)
		if !ok {
			return fmt.Errorf("a date range is exactly {from, to} in RFC3339 format, or {preset}")
		}
		if _, err := time.Parse(time.RFC3339, text); err != nil {
			return fmt.Errorf("%s must be a date-time in RFC3339 format", key)
		}
	}
	return nil
}
