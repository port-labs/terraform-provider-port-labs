// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// blueprintPermissionsRuleVariant is one variant of the Entities query rule union (spec def-1): the keys it requires and allows.
type blueprintPermissionsRuleVariant struct {
	name     string
	required []string
	allowed  []string
}

var (
	blueprintPermissionsPolicyDateRule     = blueprintPermissionsRuleVariant{"Date", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
	blueprintPermissionsPolicyEmptyRule    = blueprintPermissionsRuleVariant{"Empty", []string{"operator", "property"}, []string{"operator", "property"}}
	blueprintPermissionsPolicyNumberRule   = blueprintPermissionsRuleVariant{"Number", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
	blueprintPermissionsPolicyExpiredRule  = blueprintPermissionsRuleVariant{"Expired", []string{"operator", "property"}, []string{"operator", "property"}}
	blueprintPermissionsPolicyStringRule   = blueprintPermissionsRuleVariant{"String", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
	blueprintPermissionsPolicyRelationRule = blueprintPermissionsRuleVariant{"Relation", []string{"operator", "value", "blueprint"},
		[]string{"operator", "value", "blueprint", "direction", "required"}}
	blueprintPermissionsPolicySchemaRule   = blueprintPermissionsRuleVariant{"Property schema", []string{"operator", "propertySchema"}, []string{"operator", "propertySchema", "value"}}
	blueprintPermissionsPolicyMatchAnyRule = blueprintPermissionsRuleVariant{"matchAny", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
)

var blueprintPermissionsPolicyOperatorVariants = map[string]blueprintPermissionsRuleVariant{
	"between": blueprintPermissionsPolicyDateRule, "notBetween": blueprintPermissionsPolicyDateRule,
	">": blueprintPermissionsPolicyNumberRule, ">=": blueprintPermissionsPolicyNumberRule, "<": blueprintPermissionsPolicyNumberRule, "<=": blueprintPermissionsPolicyNumberRule,
	"isEmpty": blueprintPermissionsPolicyEmptyRule, "isNotEmpty": blueprintPermissionsPolicyEmptyRule,
	"isExpired": blueprintPermissionsPolicyExpiredRule, "isNotExpired": blueprintPermissionsPolicyExpiredRule,
	"=": blueprintPermissionsPolicyStringRule, "!=": blueprintPermissionsPolicyStringRule, "containsAny": blueprintPermissionsPolicyStringRule, "contains": blueprintPermissionsPolicyStringRule,
	"doesNotContains": blueprintPermissionsPolicyStringRule, "beginsWith": blueprintPermissionsPolicyStringRule, "doesNotBeginsWith": blueprintPermissionsPolicyStringRule,
	"endsWith": blueprintPermissionsPolicyStringRule, "doesNotEndsWith": blueprintPermissionsPolicyStringRule, "in": blueprintPermissionsPolicyStringRule, "notIn": blueprintPermissionsPolicyStringRule,
	"relatedTo": blueprintPermissionsPolicyRelationRule,
	"matchAny":  blueprintPermissionsPolicyMatchAnyRule,
}

var blueprintPermissionsPolicySchemaOperators = map[string]bool{"=": true, "!=": true, "contains": true}

type blueprintPermissionsPolicy struct{}

// BlueprintPermissionsPolicy validates a permissions `policy`: a JSON object in the Entities query format of the
// Port API (spec def-1). Every variant of the rule union is checked for its required and allowed keys.
func BlueprintPermissionsPolicy() validator.String {
	return blueprintPermissionsPolicy{}
}

func (blueprintPermissionsPolicy) Description(_ context.Context) string {
	return "must be a JSON Entities query: an object with `combinator` (`and` or `or`) and `rules`"
}

func (blueprintPermissionsPolicy) MarkdownDescription(_ context.Context) string {
	return "Must be a JSON Entities query: an object with `combinator` (`and` or `or`) and `rules`."
}

func (blueprintPermissionsPolicy) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := ValidateBlueprintPermissionsPolicy(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid permissions policy", err.Error())
	}
}

// ValidateBlueprintPermissionsPolicy reports the first rule of the Entities query a policy breaks, or nil.
// Malformed JSON is left to the jsontypes check of the attribute, so it is not reported twice.
func ValidateBlueprintPermissionsPolicy(raw string) error {
	if !json.Valid([]byte(raw)) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return fmt.Errorf("policy is not valid JSON: %w", err)
	}
	return validateBlueprintPermissionsPolicyGroup(parsed, "policy")
}

func validateBlueprintPermissionsPolicyGroup(value any, at string) error {
	group, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s must be a JSON object with `combinator` and `rules`", at)
	}
	for _, key := range sortedBlueprintPermissionsPolicyKeys(group) {
		if key != "combinator" && key != "rules" {
			return fmt.Errorf("%s has unsupported key %q: only `combinator` and `rules` are allowed", at, key)
		}
	}
	combinator, hasCombinator := group["combinator"]
	if !hasCombinator {
		return fmt.Errorf("%s is missing required key `combinator` (`and` or `or`)", at)
	}
	if text, isString := combinator.(string); !isString || (text != "and" && text != "or") {
		return fmt.Errorf("%s.combinator must be `and` or `or`", at)
	}
	rulesValue, hasRules := group["rules"]
	if !hasRules {
		return fmt.Errorf("%s is missing required key `rules` (an array)", at)
	}
	rules, isArray := rulesValue.([]any)
	if !isArray {
		return fmt.Errorf("%s.rules must be an array", at)
	}
	for i, rule := range rules {
		if err := validateBlueprintPermissionsPolicyRule(rule, fmt.Sprintf("%s.rules[%d]", at, i)); err != nil {
			return err
		}
	}
	return nil
}

func validateBlueprintPermissionsPolicyRule(value any, at string) error {
	rule, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s must be a JSON object", at)
	}
	if _, nested := rule["combinator"]; nested {
		return validateBlueprintPermissionsPolicyGroup(rule, at)
	}
	if _, nested := rule["rules"]; nested {
		return validateBlueprintPermissionsPolicyGroup(rule, at)
	}

	operator, isString := rule["operator"].(string)
	if !isString {
		return fmt.Errorf("%s is missing required key `operator` (a string)", at)
	}
	variant, known := blueprintPermissionsPolicyOperatorVariants[operator]
	if !known {
		return fmt.Errorf("%s has unsupported operator %q", at, operator)
	}
	if _, hasSchema := rule["propertySchema"]; hasSchema {
		if !blueprintPermissionsPolicySchemaOperators[operator] {
			return fmt.Errorf("%s: operator %q is not valid for a Property schema rule (use `=`, `!=` or `contains`)", at, operator)
		}
		variant = blueprintPermissionsPolicySchemaRule
	}
	if err := checkBlueprintPermissionsPolicyKeys(rule, variant, at); err != nil {
		return err
	}
	return checkBlueprintPermissionsPolicyRuleValues(rule, operator, variant, at)
}

func checkBlueprintPermissionsPolicyKeys(rule map[string]any, variant blueprintPermissionsRuleVariant, at string) error {
	for _, key := range variant.required {
		if _, present := rule[key]; !present {
			return fmt.Errorf("%s (%s rule) is missing required key %q", at, variant.name, key)
		}
	}
	allowed := make(map[string]bool, len(variant.allowed))
	for _, key := range variant.allowed {
		allowed[key] = true
	}
	for _, key := range sortedBlueprintPermissionsPolicyKeys(rule) {
		if !allowed[key] {
			return fmt.Errorf("%s (%s rule) has unsupported key %q: allowed keys are %s", at, variant.name, key,
				strings.Join(variant.allowed, ", "))
		}
	}
	return nil
}

func checkBlueprintPermissionsPolicyRuleValues(rule map[string]any, operator string, variant blueprintPermissionsRuleVariant, at string) error {
	if property, present := rule["property"]; present {
		if err := checkBlueprintPermissionsPolicyProperty(property, variant.name == blueprintPermissionsPolicyMatchAnyRule.name, at+".property"); err != nil {
			return err
		}
	}
	if variant.name == blueprintPermissionsPolicyRelationRule.name {
		if _, isString := rule["blueprint"].(string); !isString {
			return fmt.Errorf("%s.blueprint must be a string", at)
		}
		if direction, present := rule["direction"]; present && direction != "upstream" && direction != "downstream" {
			return fmt.Errorf("%s.direction must be `upstream` or `downstream`", at)
		}
		if required, present := rule["required"]; present {
			if _, isBool := required.(bool); !isBool {
				return fmt.Errorf("%s.required must be a boolean", at)
			}
		}
		if !isBlueprintPermissionsStringOrStringArray(rule["value"]) {
			return fmt.Errorf("%s.value must be a string or an array of strings for operator %q", at, operator)
		}
	}
	return nil
}

func checkBlueprintPermissionsPolicyProperty(property any, allowPath bool, at string) error {
	switch typed := property.(type) {
	case string:
		return nil
	case map[string]any:
		if _, hasPath := typed["path"]; hasPath && allowPath {
			if path, isArray := typed["path"].([]any); !isArray || len(path) == 0 {
				return fmt.Errorf("%s.path must be a non-empty array", at)
			}
			return nil
		}
		context, hasContext := typed["context"].(string)
		_, hasProperty := typed["property"].(string)
		if !hasContext || !hasProperty || (context != "user" && context != "userTeams") {
			return fmt.Errorf("%s must be a string or a user-context object with `property` and `context` (`user` or `userTeams`)", at)
		}
		return nil
	default:
		return fmt.Errorf("%s must be a string or a user-context object", at)
	}
}

func isBlueprintPermissionsStringOrStringArray(value any) bool {
	switch typed := value.(type) {
	case string:
		return true
	case []any:
		for _, item := range typed {
			if _, isString := item.(string); !isString {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func sortedBlueprintPermissionsPolicyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
