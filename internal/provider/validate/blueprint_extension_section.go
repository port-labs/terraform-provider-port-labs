// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var (
	blueprintExtensionKeyPattern        = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)
	blueprintExtensionMirrorPathPattern = regexp.MustCompile(`^(?:[A-Za-z0-9@_=\-$]+\.)+?(\w|\$|@|-)*?[^\.]+$`)
)

// BlueprintExtensionPropertyTypes are the property types of `schema.properties`.
var BlueprintExtensionPropertyTypes = []string{"string", "number", "boolean", "object", "array"}

// BlueprintExtensionPropertyFormats are the `format` values the spec allows on a schema property.
var BlueprintExtensionPropertyFormats = []string{
	"date-time", "url", "email", "idn-email", "ipv4", "ipv6", "markdown", "yaml", "user", "blueprints", "team",
	"timer", "duration", "proto", "labeled-url", "label",
}

// BlueprintExtensionCalculationFormats are the `format` values the spec allows on a calculation property.
var BlueprintExtensionCalculationFormats = []string{
	"date-time", "url", "email", "idn-email", "ipv4", "ipv6", "markdown", "yaml", "user", "team", "duration",
	"proto", "labeled-url", "label",
}

var (
	blueprintExtensionRelationKeys    = []string{"title", "target", "required", "many", "description", "type", "union"}
	blueprintExtensionMirrorKeys      = []string{"path", "title"}
	blueprintExtensionCalculationKeys = []string{
		"title", "calculation", "type", "description", "icon", "format", "labelConfig", "dateFormat", "spec",
		"specAuthentication", "colorized", "colors", "items",
	}
)

// BlueprintExtensionPropertiesJSON validates the `properties` document.
type BlueprintExtensionPropertiesJSON struct{}

// BlueprintExtensionRelationsJSON validates the `relations` document.
type BlueprintExtensionRelationsJSON struct{}

// BlueprintExtensionMirrorPropertiesJSON validates the `mirror_properties` document.
type BlueprintExtensionMirrorPropertiesJSON struct{}

// BlueprintExtensionCalculationPropertiesJSON validates the `calculation_properties` document.
type BlueprintExtensionCalculationPropertiesJSON struct{}

const blueprintExtensionSectionSummary = "must be a JSON object keyed by identifier; keys use letters, digits and `@_=-` (at most 100 characters) and every value is an object"

func (BlueprintExtensionPropertiesJSON) Description(_ context.Context) string {
	return blueprintExtensionSectionSummary + "; each property needs a `type`"
}

func (v BlueprintExtensionPropertiesJSON) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (BlueprintExtensionRelationsJSON) Description(_ context.Context) string {
	return blueprintExtensionSectionSummary + "; each relation needs `target`, `required` and `many`"
}

func (v BlueprintExtensionRelationsJSON) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (BlueprintExtensionMirrorPropertiesJSON) Description(_ context.Context) string {
	return blueprintExtensionSectionSummary + "; each mirror property needs a `path`"
}

func (v BlueprintExtensionMirrorPropertiesJSON) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (BlueprintExtensionCalculationPropertiesJSON) Description(_ context.Context) string {
	return blueprintExtensionSectionSummary + "; each calculation property needs `calculation` and `type`"
}

func (v BlueprintExtensionCalculationPropertiesJSON) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (BlueprintExtensionPropertiesJSON) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	validateBlueprintExtensionSection(req, resp, "properties", checkBlueprintExtensionPropertyEntry)
}

func (BlueprintExtensionRelationsJSON) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	validateBlueprintExtensionSection(req, resp, "relations", checkBlueprintExtensionRelationEntry)
}

func (BlueprintExtensionMirrorPropertiesJSON) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	validateBlueprintExtensionSection(req, resp, "mirror_properties", checkBlueprintExtensionMirrorEntry)
}

func (BlueprintExtensionCalculationPropertiesJSON) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	validateBlueprintExtensionSection(req, resp, "calculation_properties", checkBlueprintExtensionCalculationEntry)
}

// BlueprintExtensionParseSection parses a section document into its entries. A null document is not an object.
func BlueprintExtensionParseSection(raw string) (map[string]any, error) {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("value must be valid JSON: %w", err)
	}
	doc, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("value must be a JSON object keyed by identifier")
	}
	return doc, nil
}

func validateBlueprintExtensionSection(req validator.StringRequest, resp *validator.StringResponse, section string, check func(map[string]any) []string) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	doc, err := BlueprintExtensionParseSection(req.ConfigValue.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+section+" document", err.Error())
		return
	}
	keys := make([]string, 0, len(doc))
	for key := range doc {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if len(key) > 100 || !blueprintExtensionKeyPattern.MatchString(key) {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+section+" key",
				fmt.Sprintf("Key %q must use letters, digits and `@_=-` and be at most 100 characters.", key))
			continue
		}
		entry, ok := doc[key].(map[string]any)
		if !ok {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+section+" entry",
				fmt.Sprintf("Entry %q must be an object. Omit the key to remove it from Port; null is rejected.", key))
			continue
		}
		for _, problem := range check(entry) {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+section+" entry", fmt.Sprintf("Entry %q: %s", key, problem))
		}
	}
}

func blueprintExtensionRequireString(entry map[string]any, field string) (string, string) {
	v, present := entry[field]
	if !present || v == nil {
		return "", fmt.Sprintf("`%s` is required.", field)
	}
	s, ok := v.(string)
	if !ok || s == "" {
		return "", fmt.Sprintf("`%s` must be a non-empty string.", field)
	}
	return s, ""
}

func blueprintExtensionRequireBool(entry map[string]any, field string) (bool, string) {
	v, present := entry[field]
	if !present || v == nil {
		return false, fmt.Sprintf("`%s` is required.", field)
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Sprintf("`%s` must be a boolean.", field)
	}
	return b, ""
}

func blueprintExtensionCheckOneOf(entry map[string]any, field string, allowed []string) []string {
	v, present := entry[field]
	if !present || v == nil {
		return nil
	}
	s, ok := v.(string)
	if ok {
		for _, a := range allowed {
			if a == s {
				return nil
			}
		}
	}
	return []string{fmt.Sprintf("`%s` must be one of %s.", field, strings.Join(allowed, ", "))}
}

func blueprintExtensionCheckTitle(entry map[string]any) []string {
	v, present := entry["title"]
	if !present || v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return []string{"`title` must be a string."}
	}
	if utf8.RuneCountInString(s) > 100 {
		return []string{"`title` must be at most 100 characters."}
	}
	return nil
}

func blueprintExtensionCheckKnownFields(entry map[string]any, allowed []string) []string {
	var problems []string
	fields := make([]string, 0, len(entry))
	for field := range entry {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	for _, field := range fields {
		known := false
		for _, a := range allowed {
			if a == field {
				known = true
				break
			}
		}
		if !known {
			problems = append(problems, fmt.Sprintf("unknown field `%s`; allowed fields are %s.", field, strings.Join(allowed, ", ")))
		}
	}
	return problems
}

func checkBlueprintExtensionPropertyEntry(entry map[string]any) []string {
	var problems []string
	if _, problem := blueprintExtensionRequireString(entry, "type"); problem != "" {
		problems = append(problems, problem)
	} else {
		problems = append(problems, blueprintExtensionCheckOneOf(entry, "type", BlueprintExtensionPropertyTypes)...)
	}
	problems = append(problems, blueprintExtensionCheckOneOf(entry, "format", BlueprintExtensionPropertyFormats)...)
	return append(problems, blueprintExtensionCheckTitle(entry)...)
}

func checkBlueprintExtensionRelationEntry(entry map[string]any) []string {
	problems := blueprintExtensionCheckKnownFields(entry, blueprintExtensionRelationKeys)
	if _, problem := blueprintExtensionRequireString(entry, "target"); problem != "" {
		problems = append(problems, problem)
	}
	if _, problem := blueprintExtensionRequireBool(entry, "required"); problem != "" {
		problems = append(problems, problem)
	}
	many, problem := blueprintExtensionRequireBool(entry, "many")
	if problem != "" {
		problems = append(problems, problem)
	} else if union, ok := entry["union"]; ok && union != nil && union != false && !many {
		problems = append(problems, "`union` needs `many` to be true.")
	}
	return append(problems, blueprintExtensionCheckTitle(entry)...)
}

func checkBlueprintExtensionMirrorEntry(entry map[string]any) []string {
	problems := blueprintExtensionCheckKnownFields(entry, blueprintExtensionMirrorKeys)
	if path, problem := blueprintExtensionRequireString(entry, "path"); problem != "" {
		problems = append(problems, problem)
	} else if !blueprintExtensionMirrorPathPattern.MatchString(path) {
		problems = append(problems, "`path` must be a dotted path such as `relation.property`.")
	}
	return append(problems, blueprintExtensionCheckTitle(entry)...)
}

func checkBlueprintExtensionCalculationEntry(entry map[string]any) []string {
	problems := blueprintExtensionCheckKnownFields(entry, blueprintExtensionCalculationKeys)
	if _, problem := blueprintExtensionRequireString(entry, "calculation"); problem != "" {
		problems = append(problems, problem)
	}
	if _, problem := blueprintExtensionRequireString(entry, "type"); problem != "" {
		problems = append(problems, problem)
	} else {
		problems = append(problems, blueprintExtensionCheckOneOf(entry, "type", BlueprintExtensionPropertyTypes)...)
	}
	problems = append(problems, blueprintExtensionCheckOneOf(entry, "format", BlueprintExtensionCalculationFormats)...)
	return append(problems, blueprintExtensionCheckTitle(entry)...)
}
