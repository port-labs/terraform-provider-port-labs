// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// scorecardGroupComparisonOperators lists the operators of the comparison condition variants.
var scorecardGroupComparisonOperators = []string{
	"=", "!=", ">", "<", ">=", "<=", "contains", "doesNotContains", "beginsWith", "doesNotBeginsWith", "endsWith", "doesNotEndsWith",
}

var scorecardGroupDatePresets = []string{
	"today", "tomorrow", "yesterday", "lastWeek", "last2Weeks", "lastMonth", "last3Months", "last6Months", "last12Months",
}

// scorecardGroupConditionValidator validates one element of a query's conditions list against the seven variants of
// the spec.
type scorecardGroupConditionValidator struct{}

func (scorecardGroupConditionValidator) Description(_ context.Context) string {
	return "JSON object that matches one of the condition variants of the Port API"
}

func (v scorecardGroupConditionValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (scorecardGroupConditionValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	text := req.ConfigValue.ValueString()
	if !json.Valid([]byte(text)) {
		// The framework does not run the element type's own validation for list elements, so report it here.
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON String Value",
			fmt.Sprintf("A string value was provided that is not valid JSON string format (RFC 7159).\n\nGiven Value: %s", text))
		return
	}
	if problem := scorecardGroupConditionProblem(text); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid condition",
			fmt.Sprintf("%s: %s", scorecardGroupElementLabel(req), problem))
	}
}

func scorecardGroupElementLabel(req validator.StringRequest) string {
	steps := req.Path.Steps()
	if len(steps) > 0 {
		last := steps[len(steps)-1].String()
		return "conditions element " + strings.Trim(last, "[]")
	}
	return "condition"
}

// scorecardGroupConditionProblem returns why a condition JSON is not one of the spec variants, or "" when it is.
func scorecardGroupConditionProblem(text string) string {
	decoded, err := decodeScorecardGroupJSON(text)
	if err != nil {
		return "must be valid JSON"
	}
	condition, ok := decoded.(map[string]any)
	if !ok {
		return "must be a JSON object such as {\"property\":\"x\",\"operator\":\"=\",\"value\":\"y\"}"
	}
	for key := range condition {
		switch key {
		case "property", "relation", "operator", "value", "not":
		default:
			return fmt.Sprintf("unknown key %q; allowed keys are property, relation, operator, value and not", key)
		}
	}
	_, hasProperty := condition["property"]
	_, hasRelation := condition["relation"]
	switch {
	case hasProperty && hasRelation:
		return "set either property or relation, not both"
	case !hasProperty && !hasRelation:
		return "property or relation is required"
	}
	target := "property"
	if hasRelation {
		target = "relation"
	}
	if _, isString := condition[target].(string); !isString {
		return target + " must be a string"
	}
	operator, ok := condition["operator"].(string)
	if !ok {
		if _, present := condition["operator"]; present {
			return "operator must be a string"
		}
		return "operator is required"
	}
	value, hasValue := condition["value"]
	notValue, hasNot := condition["not"]

	switch operator {
	case "isEmpty", "isNotEmpty":
		if hasValue {
			return fmt.Sprintf("operator %s takes no value", operator)
		}
		if hasNot {
			if _, isBool := notValue.(bool); !isBool {
				return "not must be a boolean"
			}
		}
		return ""
	}
	if hasNot {
		return "not is allowed only with the operators isEmpty and isNotEmpty"
	}
	if !hasValue {
		return fmt.Sprintf("operator %s requires a value", operator)
	}
	switch operator {
	case "between", "notBetween":
		if target != "property" {
			return fmt.Sprintf("operator %s is available for property conditions only", operator)
		}
		return scorecardGroupDateRangeProblem(operator, value)
	case "containsAny", "in":
		if !scorecardGroupStringList(value) {
			return fmt.Sprintf("operator %s requires a list of strings as value", operator)
		}
		return ""
	}
	for _, candidate := range scorecardGroupComparisonOperators {
		if candidate != operator {
			continue
		}
		if object, isObject := value.(map[string]any); isObject && operator == "=" {
			if target != "property" {
				return "a date range value is available for property conditions only"
			}
			return scorecardGroupDateRangeProblem(operator, object)
		}
		switch typed := value.(type) {
		case string, bool, json.Number:
			return ""
		case []any:
			if scorecardGroupStringList(typed) {
				return ""
			}
		}
		return fmt.Sprintf("operator %s requires a string, number, boolean or list of strings as value", operator)
	}
	return fmt.Sprintf("unknown operator %q; allowed operators are between, notBetween, containsAny, in, isEmpty, isNotEmpty and %s",
		operator, strings.Join(scorecardGroupComparisonOperators, ", "))
}

func scorecardGroupStringList(value any) bool {
	list, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		if _, isString := item.(string); !isString {
			return false
		}
	}
	return true
}

func scorecardGroupDateRangeProblem(operator string, value any) string {
	const shape = "requires a value of the form {\"from\":\"<date>\",\"to\":\"<date>\"} or {\"preset\":\"<preset>\"}"
	object, ok := value.(map[string]any)
	if !ok {
		return fmt.Sprintf("operator %s %s", operator, shape)
	}
	if preset, hasPreset := object["preset"]; hasPreset {
		if len(object) != 1 {
			return "a preset value must not have other keys"
		}
		name, isString := preset.(string)
		for _, allowed := range scorecardGroupDatePresets {
			if isString && name == allowed {
				return ""
			}
		}
		return fmt.Sprintf("preset must be one of %s", strings.Join(scorecardGroupDatePresets, ", "))
	}
	_, fromString := object["from"].(string)
	_, toString := object["to"].(string)
	if len(object) != 2 || !fromString || !toString {
		return fmt.Sprintf("operator %s %s", operator, shape)
	}
	return ""
}
