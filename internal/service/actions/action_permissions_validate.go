// SPDX-License-Identifier: MPL-2.0

package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// validActionPermissionsIdentifier reports whether value is an action identifier Port accepts: not empty, not
// "." or "..", and only Unicode letters, digits and the characters @ _ . + : = -.
func validActionPermissionsIdentifier(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	for _, r := range value {
		if unicode.IsLetter(r) || (r >= '0' && r <= '9') || strings.ContainsRune("@_.+:=-", r) {
			continue
		}
		return false
	}
	return true
}

const actionPermissionsIdentifierRule = "must be a Port action identifier: letters, digits and the characters @ _ . + : = -, and not empty, . or .."

// actionPermissionsIdentifierValidator validates action_identifier at plan time. Null and unknown values pass.
type actionPermissionsIdentifierValidator struct{}

var _ validator.String = actionPermissionsIdentifierValidator{}

func (actionPermissionsIdentifierValidator) Description(context.Context) string {
	return actionPermissionsIdentifierRule
}

func (v actionPermissionsIdentifierValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (actionPermissionsIdentifierValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !validActionPermissionsIdentifier(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid action identifier",
			"An action identifier must not be empty, . or .., and may contain only letters, digits and the characters @ _ . + : = -. Got: "+req.ConfigValue.ValueString(),
		)
	}
}

// actionPermissionsNonEmptyObjectValidator rejects a configured execute or approve object whose children are all
// null: such an object writes nothing and cannot round-trip. Null and unknown objects pass.
type actionPermissionsNonEmptyObjectValidator struct{}

var _ validator.Object = actionPermissionsNonEmptyObjectValidator{}

func (actionPermissionsNonEmptyObjectValidator) Description(context.Context) string {
	return "must set at least one of its attributes"
}

func (v actionPermissionsNonEmptyObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (actionPermissionsNonEmptyObjectValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, value := range req.ConfigValue.Attributes() {
		if !value.IsNull() {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(
		req.Path,
		"Empty permissions object",
		"The object must set at least one of its attributes. An empty object writes nothing to Port; remove it, or set a list to [] to clear it.",
	)
}

// actionPermissionsRuleVariant is one variant of the Entities query rule union (spec def-1): the keys it
// requires and allows.
type actionPermissionsRuleVariant struct {
	name     string
	required []string
	allowed  []string
}

var (
	actionPermissionsDateRule     = actionPermissionsRuleVariant{"Date", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
	actionPermissionsEmptyRule    = actionPermissionsRuleVariant{"Empty", []string{"operator", "property"}, []string{"operator", "property"}}
	actionPermissionsNumberRule   = actionPermissionsRuleVariant{"Number", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
	actionPermissionsExpiredRule  = actionPermissionsRuleVariant{"Expired", []string{"operator", "property"}, []string{"operator", "property"}}
	actionPermissionsStringRule   = actionPermissionsRuleVariant{"String", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
	actionPermissionsRelationRule = actionPermissionsRuleVariant{"Relation", []string{"operator", "value", "blueprint"},
		[]string{"operator", "value", "blueprint", "direction", "required"}}
	actionPermissionsSchemaRule   = actionPermissionsRuleVariant{"Property schema", []string{"operator", "propertySchema"}, []string{"operator", "propertySchema", "value"}}
	actionPermissionsMatchAnyRule = actionPermissionsRuleVariant{"matchAny", []string{"property", "operator", "value"}, []string{"property", "operator", "value"}}
)

var actionPermissionsOperatorVariants = map[string]actionPermissionsRuleVariant{
	"between": actionPermissionsDateRule, "notBetween": actionPermissionsDateRule,
	">": actionPermissionsNumberRule, ">=": actionPermissionsNumberRule, "<": actionPermissionsNumberRule, "<=": actionPermissionsNumberRule,
	"isEmpty": actionPermissionsEmptyRule, "isNotEmpty": actionPermissionsEmptyRule,
	"isExpired": actionPermissionsExpiredRule, "isNotExpired": actionPermissionsExpiredRule,
	"=": actionPermissionsStringRule, "!=": actionPermissionsStringRule, "containsAny": actionPermissionsStringRule, "contains": actionPermissionsStringRule,
	"doesNotContains": actionPermissionsStringRule, "beginsWith": actionPermissionsStringRule, "doesNotBeginsWith": actionPermissionsStringRule,
	"endsWith": actionPermissionsStringRule, "doesNotEndsWith": actionPermissionsStringRule, "in": actionPermissionsStringRule, "notIn": actionPermissionsStringRule,
	"relatedTo": actionPermissionsRelationRule,
	"matchAny":  actionPermissionsMatchAnyRule,
}

var actionPermissionsSchemaOperators = map[string]bool{"=": true, "!=": true, "contains": true}

const actionPermissionsPolicyRule = "must be a JSON object with exactly the keys `queries` (an object of at least one Entities query, each with `combinator` and `rules`) and `conditions` (an array of at least one non-empty string)"

// actionPermissionsPolicyValidator validates policy at plan time. Null and unknown values pass. Malformed JSON is
// reported by the jsontypes check of the attribute, so it is not reported twice.
type actionPermissionsPolicyValidator struct{}

var _ validator.String = actionPermissionsPolicyValidator{}

func (actionPermissionsPolicyValidator) Description(context.Context) string {
	return actionPermissionsPolicyRule
}

func (v actionPermissionsPolicyValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (actionPermissionsPolicyValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateActionPermissionsPolicy(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid permissions policy", err.Error())
	}
}

// validateActionPermissionsPolicy reports the first rule a policy breaks, or nil.
func validateActionPermissionsPolicy(raw string) error {
	if !json.Valid([]byte(raw)) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return fmt.Errorf("policy is not valid JSON: %w", err)
	}
	policy, ok := parsed.(map[string]any)
	if !ok {
		return fmt.Errorf("policy must be a JSON object with the keys `queries` and `conditions`")
	}
	for _, key := range sortedActionPermissionsKeys(policy) {
		if key != "queries" && key != "conditions" {
			return fmt.Errorf("policy has unsupported key %q: only `queries` and `conditions` are allowed", key)
		}
	}
	queriesValue, hasQueries := policy["queries"]
	if !hasQueries {
		return fmt.Errorf("policy is missing required key `queries` (an object of Entities queries)")
	}
	queries, ok := queriesValue.(map[string]any)
	if !ok {
		return fmt.Errorf("policy.queries must be an object of Entities queries")
	}
	if len(queries) == 0 {
		return fmt.Errorf("policy.queries must hold at least one query")
	}
	for _, name := range sortedActionPermissionsKeys(queries) {
		if err := validateActionPermissionsPolicyGroup(queries[name], "policy.queries."+name); err != nil {
			return err
		}
	}
	conditionsValue, hasConditions := policy["conditions"]
	if !hasConditions {
		return fmt.Errorf("policy is missing required key `conditions` (an array of JQ expressions)")
	}
	conditions, ok := conditionsValue.([]any)
	if !ok {
		return fmt.Errorf("policy.conditions must be an array of JQ expressions")
	}
	if len(conditions) == 0 {
		return fmt.Errorf("policy.conditions must hold at least one JQ expression")
	}
	for i, condition := range conditions {
		if text, isString := condition.(string); !isString || text == "" {
			return fmt.Errorf("policy.conditions[%d] must be a non-empty string", i)
		}
	}
	return nil
}

func validateActionPermissionsPolicyGroup(value any, at string) error {
	group, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s must be a JSON object with `combinator` and `rules`", at)
	}
	for _, key := range sortedActionPermissionsKeys(group) {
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
		if err := validateActionPermissionsPolicyRule(rule, fmt.Sprintf("%s.rules[%d]", at, i)); err != nil {
			return err
		}
	}
	return nil
}

func validateActionPermissionsPolicyRule(value any, at string) error {
	rule, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s must be a JSON object", at)
	}
	if _, nested := rule["combinator"]; nested {
		return validateActionPermissionsPolicyGroup(rule, at)
	}
	if _, nested := rule["rules"]; nested {
		return validateActionPermissionsPolicyGroup(rule, at)
	}

	operator, isString := rule["operator"].(string)
	if !isString {
		return fmt.Errorf("%s is missing required key `operator` (a string)", at)
	}
	variant, known := actionPermissionsOperatorVariants[operator]
	if !known {
		return fmt.Errorf("%s has unsupported operator %q", at, operator)
	}
	if _, hasSchema := rule["propertySchema"]; hasSchema {
		if !actionPermissionsSchemaOperators[operator] {
			return fmt.Errorf("%s: operator %q is not valid for a Property schema rule (use `=`, `!=` or `contains`)", at, operator)
		}
		variant = actionPermissionsSchemaRule
	}
	if err := checkActionPermissionsPolicyKeys(rule, variant, at); err != nil {
		return err
	}
	return checkActionPermissionsPolicyRuleValues(rule, operator, variant, at)
}

func checkActionPermissionsPolicyKeys(rule map[string]any, variant actionPermissionsRuleVariant, at string) error {
	for _, key := range variant.required {
		if _, present := rule[key]; !present {
			return fmt.Errorf("%s (%s rule) is missing required key %q", at, variant.name, key)
		}
	}
	allowed := make(map[string]bool, len(variant.allowed))
	for _, key := range variant.allowed {
		allowed[key] = true
	}
	for _, key := range sortedActionPermissionsKeys(rule) {
		if !allowed[key] {
			return fmt.Errorf("%s (%s rule) has unsupported key %q: allowed keys are %s", at, variant.name, key,
				strings.Join(variant.allowed, ", "))
		}
	}
	return nil
}

func checkActionPermissionsPolicyRuleValues(rule map[string]any, operator string, variant actionPermissionsRuleVariant, at string) error {
	if property, present := rule["property"]; present {
		if err := checkActionPermissionsPolicyProperty(property, variant.name == actionPermissionsMatchAnyRule.name, at+".property"); err != nil {
			return err
		}
	}
	if variant.name == actionPermissionsRelationRule.name {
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
		if !isActionPermissionsStringOrStringArray(rule["value"]) {
			return fmt.Errorf("%s.value must be a string or an array of strings for operator %q", at, operator)
		}
	}
	return nil
}

func checkActionPermissionsPolicyProperty(property any, allowPath bool, at string) error {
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

func isActionPermissionsStringOrStringArray(value any) bool {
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

func sortedActionPermissionsKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
