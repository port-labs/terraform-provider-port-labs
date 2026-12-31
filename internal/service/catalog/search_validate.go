// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// searchRulesValidator checks a search `rules` JSON array against the request schema of
// POST /v1/entities/search: nested groups, and for every other rule the required and allowed keys, the operator
// and the kind of each member of the variant it matches. Property names, value formats and blueprint existence
// are checked by Port.
type searchRulesValidator struct{}

var _ validator.String = searchRulesValidator{}

func (searchRulesValidator) Description(_ context.Context) string {
	return "must be a JSON array of search rules and nested groups that match Port's search rule schema"
}

func (searchRulesValidator) MarkdownDescription(_ context.Context) string {
	return "Must be a JSON array of search rules and nested groups that match Port's search rule schema."
}

func (searchRulesValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, problem := range searchRulesProblems(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid search rules", problem)
	}
}

// searchRulesProblems returns one message per problem, each starting with the JSON path of the rule.
func searchRulesProblems(raw string) []string {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return []string{"rules is not valid JSON: " + err.Error()}
	}
	list, ok := parsed.([]any)
	if !ok {
		return []string{"rules must be a JSON array of rule objects, got " + searchJSONKind(parsed)}
	}
	return searchRuleListProblems(list, "rules")
}

func searchRuleListProblems(list []any, path string) []string {
	var out []string
	for i, item := range list {
		out = append(out, searchRuleProblems(item, fmt.Sprintf("%s[%d]", path, i))...)
	}
	return out
}

func searchRuleProblems(item any, path string) []string {
	rule, ok := item.(map[string]any)
	if !ok {
		return []string{path + ": a rule must be a JSON object, got " + searchJSONKind(item)}
	}
	if _, isGroup := rule["combinator"]; isGroup {
		return searchGroupProblems(rule, path)
	}
	if _, isGroup := rule["rules"]; isGroup {
		return searchGroupProblems(rule, path)
	}

	operator, ok := rule["operator"].(string)
	if !ok {
		if _, present := rule["operator"]; present {
			return []string{path + ": operator must be a string"}
		}
		return []string{path + ": missing required key \"operator\""}
	}
	var candidates []searchRuleVariant
	for _, variant := range searchRuleVariants {
		if variant.operators[operator] {
			candidates = append(candidates, variant)
		}
	}
	if len(candidates) == 0 {
		return []string{fmt.Sprintf("%s: unknown operator %q", path, operator)}
	}
	var best []string
	for i, variant := range candidates {
		problems := searchVariantProblems(variant, rule, path)
		if len(problems) == 0 {
			return nil
		}
		if i == 0 || len(problems) < len(best) {
			best = problems
		}
	}
	return best
}

func searchGroupProblems(group map[string]any, path string) []string {
	var out []string
	for _, key := range searchSortedKeys(group) {
		if key != "combinator" && key != "rules" {
			out = append(out, fmt.Sprintf("%s: unexpected key %q in a nested group (only \"combinator\" and \"rules\" are allowed)", path, key))
		}
	}
	combinator, hasCombinator := group["combinator"]
	switch value, isString := combinator.(string); {
	case !hasCombinator:
		out = append(out, path+": missing required key \"combinator\" in a nested group")
	case !isString || (value != "and" && value != "or"):
		out = append(out, path+": combinator must be \"and\" or \"or\"")
	}
	rules, hasRules := group["rules"]
	if !hasRules {
		return append(out, path+": missing required key \"rules\" in a nested group")
	}
	list, ok := rules.([]any)
	if !ok {
		return append(out, path+".rules: must be a JSON array of rule objects, got "+searchJSONKind(rules))
	}
	return append(out, searchRuleListProblems(list, path+".rules")...)
}

// searchRuleVariant is one titled variant of the rule schema.
type searchRuleVariant struct {
	name      string
	operators map[string]bool
	required  []string
	allowed   []string
	// members maps a key to the check of its value; a missing check accepts any value.
	members map[string]func(value any, path string) []string
}

func searchSet(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

func searchVariantProblems(variant searchRuleVariant, rule map[string]any, path string) []string {
	var out []string
	for _, key := range variant.required {
		if _, ok := rule[key]; !ok {
			out = append(out, fmt.Sprintf("%s: missing required key %q for a %s rule", path, key, variant.name))
		}
	}
	allowed := searchSet(variant.allowed...)
	for _, key := range searchSortedKeys(rule) {
		if !allowed[key] {
			out = append(out, fmt.Sprintf("%s: unexpected key %q for a %s rule (allowed: %s)", path, key, variant.name, strings.Join(variant.allowed, ", ")))
			continue
		}
		if check := variant.members[key]; check != nil {
			out = append(out, check(rule[key], path+"."+key)...)
		}
	}
	return out
}

func searchSortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func searchJSONKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case json.Number:
		return "a number"
	case bool:
		return "a boolean"
	case []any:
		return "an array"
	default:
		return "an object"
	}
}

// searchUserContext accepts {"property": <string>, "context": "user" | "userTeams"}.
func searchUserContext(value any, path string) []string {
	obj, ok := value.(map[string]any)
	if !ok {
		return []string{path + ": must be an object with property and context, got " + searchJSONKind(value)}
	}
	var out []string
	if _, ok := obj["property"].(string); !ok {
		out = append(out, path+": property must be a string")
	}
	if context, ok := obj["context"].(string); !ok || (context != "user" && context != "userTeams") {
		out = append(out, path+": context must be \"user\" or \"userTeams\"")
	}
	return out
}

// searchContextedProperty accepts a property name or a user-context object.
func searchContextedProperty(value any, path string) []string {
	if _, ok := value.(string); ok {
		return nil
	}
	if _, ok := value.(map[string]any); ok {
		return searchUserContext(value, path)
	}
	return []string{path + ": must be a string or a user-context object, got " + searchJSONKind(value)}
}

func searchStringMember(value any, path string) []string {
	if _, ok := value.(string); ok {
		return nil
	}
	return []string{path + ": must be a string, got " + searchJSONKind(value)}
}

func searchObjectMember(value any, path string) []string {
	if _, ok := value.(map[string]any); ok {
		return nil
	}
	return []string{path + ": must be an object, got " + searchJSONKind(value)}
}

func searchStringValue(value any, path string) []string {
	switch v := value.(type) {
	case nil, string, json.Number, bool:
		return nil
	case []any:
		for i, element := range v {
			switch element.(type) {
			case string, json.Number, bool:
			default:
				return []string{fmt.Sprintf("%s[%d]: array elements must be strings, numbers or booleans, got %s", path, i, searchJSONKind(element))}
			}
		}
		return nil
	case map[string]any:
		return searchUserContext(value, path)
	}
	return []string{path + ": unsupported value"}
}

func searchNumberValue(value any, path string) []string {
	switch value.(type) {
	case string, json.Number:
		return nil
	case map[string]any:
		return searchUserContext(value, path)
	}
	return []string{path + ": must be a number, a date-time string or a user-context object, got " + searchJSONKind(value)}
}

func searchRelationValue(value any, path string) []string {
	switch v := value.(type) {
	case string:
		return nil
	case []any:
		for i, element := range v {
			if _, ok := element.(string); !ok {
				return []string{fmt.Sprintf("%s[%d]: must be a string, got %s", path, i, searchJSONKind(element))}
			}
		}
		return nil
	}
	return []string{path + ": must be a string or an array of strings, got " + searchJSONKind(value)}
}

func searchDirectionMember(value any, path string) []string {
	if direction, ok := value.(string); ok && (direction == "upstream" || direction == "downstream") {
		return nil
	}
	return []string{path + ": must be \"upstream\" or \"downstream\""}
}

func searchBoolMember(value any, path string) []string {
	if _, ok := value.(bool); ok {
		return nil
	}
	return []string{path + ": must be a boolean, got " + searchJSONKind(value)}
}

func searchPropertySchemaMember(value any, path string) []string {
	return searchTypedObject(value, path, true)
}

// searchTypedObject checks {type, format, items?}: type is required, items is itself {type, format}.
func searchTypedObject(value any, path string, allowItems bool) []string {
	obj, ok := value.(map[string]any)
	if !ok {
		return []string{path + ": must be an object, got " + searchJSONKind(value)}
	}
	var out []string
	for _, key := range searchSortedKeys(obj) {
		switch {
		case key == "type" || key == "format":
			out = append(out, searchStringMember(obj[key], path+"."+key)...)
		case key == "items" && allowItems:
			out = append(out, searchTypedObject(obj[key], path+".items", false)...)
		case allowItems:
			out = append(out, fmt.Sprintf("%s: unexpected key %q (allowed: type, format, items)", path, key))
		}
	}
	if _, ok := obj["type"]; !ok {
		out = append(out, path+": missing required key \"type\"")
	}
	return out
}

func searchPropertySchemaValue(value any, path string) []string {
	switch value.(type) {
	case nil, string, json.Number, bool:
		return nil
	}
	return []string{path + ": must be null, a string, a number or a boolean, got " + searchJSONKind(value)}
}

func searchMatchAnyProperty(value any, path string) []string {
	obj, ok := value.(map[string]any)
	if !ok {
		return searchContextedProperty(value, path)
	}
	if _, isPath := obj["path"]; !isPath {
		return searchContextedProperty(value, path)
	}
	var out []string
	for _, key := range searchSortedKeys(obj) {
		switch key {
		case "path":
			out = append(out, searchPathMember(obj[key], path+".path")...)
		case "fromBlueprint":
			out = append(out, searchStringMember(obj[key], path+".fromBlueprint")...)
		default:
			out = append(out, fmt.Sprintf("%s: unexpected key %q (allowed: path, fromBlueprint)", path, key))
		}
	}
	return out
}

func searchPathMember(value any, path string) []string {
	hops, ok := value.([]any)
	if !ok {
		return []string{path + ": must be an array of relation identifiers, got " + searchJSONKind(value)}
	}
	if len(hops) == 0 {
		return []string{path + ": must have at least one element"}
	}
	var out []string
	for i, hop := range hops {
		hopPath := fmt.Sprintf("%s[%d]", path, i)
		switch h := hop.(type) {
		case string:
		case map[string]any:
			for _, key := range searchSortedKeys(h) {
				switch key {
				case "relation":
					out = append(out, searchStringMember(h[key], hopPath+".relation")...)
				case "maxHops":
					number, isNumber := h[key].(json.Number)
					count, err := number.Float64()
					if !isNumber || err != nil || count < 1 || count > 15 {
						out = append(out, hopPath+".maxHops: must be a number between 1 and 15")
					}
				}
			}
		default:
			out = append(out, hopPath+": must be a relation identifier or an object with relation and maxHops")
		}
	}
	return out
}

func searchMatchAnyValue(value any, path string) []string {
	if list, ok := value.([]any); ok {
		for i, element := range list {
			if _, isString := element.(string); !isString {
				return []string{fmt.Sprintf("%s[%d]: must be a string, got %s", path, i, searchJSONKind(element))}
			}
		}
		return nil
	}
	return searchContextedProperty(value, path)
}

// searchRuleVariants lists the titled variants of the rule schema. The string variant comes first so that a
// malformed "=" rule is reported against it.
var searchRuleVariants = []searchRuleVariant{
	{
		name: "string",
		operators: searchSet("=", "!=", "containsAny", "contains", "doesNotContains", "beginsWith", "doesNotBeginsWith",
			"endsWith", "doesNotEndsWith", "in", "notIn"),
		required: []string{"property", "operator", "value"},
		allowed:  []string{"property", "operator", "value"},
		members:  map[string]func(any, string) []string{"property": searchContextedProperty, "value": searchStringValue},
	},
	{
		name:      "date",
		operators: searchSet("between", "notBetween", "="),
		required:  []string{"property", "operator", "value"},
		allowed:   []string{"property", "operator", "value"},
		members:   map[string]func(any, string) []string{"property": searchContextedProperty, "value": searchObjectMember},
	},
	{
		name:      "empty",
		operators: searchSet("isEmpty", "isNotEmpty"),
		required:  []string{"operator", "property"},
		allowed:   []string{"operator", "property"},
		members:   map[string]func(any, string) []string{"property": searchStringMember},
	},
	{
		name:      "number",
		operators: searchSet(">", ">=", "<", "<="),
		required:  []string{"property", "operator", "value"},
		allowed:   []string{"property", "operator", "value"},
		members:   map[string]func(any, string) []string{"property": searchContextedProperty, "value": searchNumberValue},
	},
	{
		name:      "expired",
		operators: searchSet("isExpired", "isNotExpired"),
		required:  []string{"operator", "property"},
		allowed:   []string{"operator", "property"},
		members:   map[string]func(any, string) []string{"property": searchStringMember},
	},
	{
		name:      "relation",
		operators: searchSet("relatedTo"),
		required:  []string{"operator", "blueprint", "value"},
		allowed:   []string{"operator", "blueprint", "value", "direction", "required"},
		members: map[string]func(any, string) []string{
			"blueprint": searchStringMember, "value": searchRelationValue,
			"direction": searchDirectionMember, "required": searchBoolMember,
		},
	},
	{
		name:      "property schema",
		operators: searchSet("=", "!=", "contains"),
		required:  []string{"operator", "propertySchema"},
		allowed:   []string{"operator", "propertySchema", "value"},
		members:   map[string]func(any, string) []string{"propertySchema": searchPropertySchemaMember, "value": searchPropertySchemaValue},
	},
	{
		name:      "matchAny",
		operators: searchSet("matchAny"),
		required:  []string{"property", "operator", "value"},
		allowed:   []string{"property", "operator", "value"},
		members:   map[string]func(any, string) []string{"property": searchMatchAnyProperty, "value": searchMatchAnyValue},
	},
}

// searchRulesIsArray reports whether raw decodes to a JSON array. Read re-checks it before sending, because a
// value that was unknown at plan time is validated only then.
func searchRulesIsArray(raw string) bool {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return false
	}
	var list []json.RawMessage
	return json.Unmarshal(trimmed, &list) == nil
}
