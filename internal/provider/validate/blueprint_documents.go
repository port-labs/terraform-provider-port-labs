// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// BlueprintDocumentKind names a JSON document attribute of port_blueprint.
type BlueprintDocumentKind string

// The JSON documents of port_blueprint. Each is checked against the pinned Port OpenAPI spec at plan time.
const (
	BlueprintSchemaDocument                BlueprintDocumentKind = "schema"
	BlueprintRelationsDocument             BlueprintDocumentKind = "relations"
	BlueprintMirrorPropertiesDocument      BlueprintDocumentKind = "mirror_properties"
	BlueprintCalculationPropertiesDocument BlueprintDocumentKind = "calculation_properties"
	BlueprintOwnershipDocument             BlueprintDocumentKind = "ownership"
	BlueprintChangelogDestinationDocument  BlueprintDocumentKind = "changelog_destination"
)

var (
	blueprintKeyPattern        = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)
	blueprintIDPattern         = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/-]+$`)
	blueprintMirrorPathPattern = regexp.MustCompile(`^(?:[A-Za-z0-9@_=\-$]+\.)+?(\w|\$|@|-)*?[^\.]+$`)

	blueprintPropertyTypes  = []string{"string", "number", "boolean", "object", "array"}
	blueprintPropertyFormat = []string{"date-time", "url", "email", "idn-email", "ipv4", "ipv6", "markdown", "yaml", "user",
		"blueprints", "team", "timer", "duration", "proto", "labeled-url", "label"}
	blueprintCalculationFormat = []string{"date-time", "url", "email", "idn-email", "ipv4", "ipv6", "markdown", "yaml", "user",
		"team", "duration", "proto", "labeled-url", "label"}
	blueprintDateFormats = []string{"relative", "12-hour", "24-hour", "iso"}
	blueprintSpecs       = []string{"open-api", "embedded-url", "async-api"}
	blueprintColors      = []string{"blue", "turquoise", "orange", "purple", "pink", "yellow", "green", "red", "gold", "silver",
		"paleBlue", "darkGray", "lightGray", "bronze", "lime", "olive", "brown"}
)

// BlueprintDocumentProblems returns every way raw breaks the rules of the document kind, in a stable order.
// An empty result means the document is valid. It reads only the document, never Port.
func BlueprintDocumentProblems(kind BlueprintDocumentKind, raw string) []string {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return []string{"value is not valid JSON: " + err.Error()}
	}
	object, ok := value.(map[string]any)
	if !ok {
		return []string{"value must be a JSON object"}
	}
	switch kind {
	case BlueprintSchemaDocument:
		return blueprintSchemaProblems(object)
	case BlueprintRelationsDocument:
		return blueprintMapProblems(object, blueprintRelationProblems)
	case BlueprintMirrorPropertiesDocument:
		return blueprintMapProblems(object, blueprintMirrorProblems)
	case BlueprintCalculationPropertiesDocument:
		return blueprintMapProblems(object, blueprintCalculationProblems)
	case BlueprintOwnershipDocument:
		return blueprintOwnershipProblems(object)
	case BlueprintChangelogDestinationDocument:
		return blueprintChangelogProblems(object)
	default:
		return []string{fmt.Sprintf("unknown document kind %q", kind)}
	}
}

type blueprintDocumentValidator struct {
	kind BlueprintDocumentKind
}

// BlueprintDocument validates a JSON document attribute of port_blueprint against the Port API's rules.
func BlueprintDocument(kind BlueprintDocumentKind) validator.String {
	return blueprintDocumentValidator{kind: kind}
}

func (v blueprintDocumentValidator) Description(_ context.Context) string {
	return fmt.Sprintf("must be a JSON object that follows the Port API rules for %s", v.kind)
}

func (v blueprintDocumentValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v blueprintDocumentValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, problem := range BlueprintDocumentProblems(v.kind, req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+string(v.kind)+" document", problem)
	}
}

func blueprintMapProblems(object map[string]any, check func(string, map[string]any) []string) []string {
	var problems []string
	for _, key := range blueprintSortedKeys(object) {
		if problem := blueprintKeyProblem(key); problem != "" {
			problems = append(problems, problem)
		}
		definition, ok := object[key].(map[string]any)
		if !ok {
			problems = append(problems, fmt.Sprintf("%q must be an object", key))
			continue
		}
		problems = append(problems, check(key, definition)...)
	}
	return problems
}

func blueprintKeyProblem(key string) string {
	if len(key) > 100 || !blueprintKeyPattern.MatchString(key) {
		return fmt.Sprintf("key %q must be 1 to 100 characters from letters, digits, and `@_=-\\`", key)
	}
	return ""
}

func blueprintSchemaProblems(object map[string]any) []string {
	var problems []string
	problems = append(problems, blueprintUnknownKeys("schema", object, "properties", "required")...)
	properties, ok := object["properties"]
	if !ok {
		return append(problems, "schema must contain `properties`")
	}
	propertyMap, ok := properties.(map[string]any)
	if !ok {
		return append(problems, "schema `properties` must be an object")
	}
	for _, key := range blueprintSortedKeys(propertyMap) {
		if problem := blueprintKeyProblem(key); problem != "" {
			problems = append(problems, problem)
		}
		definition, ok := propertyMap[key].(map[string]any)
		if !ok {
			problems = append(problems, fmt.Sprintf("property %q must be an object", key))
			continue
		}
		problems = append(problems, blueprintPropertyProblems(key, definition)...)
	}
	if required, ok := object["required"]; ok {
		items, isList := required.([]any)
		if !isList {
			return append(problems, "schema `required` must be a list of property identifiers")
		}
		for _, item := range items {
			if name, isString := item.(string); !isString || name == "" {
				problems = append(problems, "schema `required` items must be non-empty strings")
				break
			}
		}
	}
	return problems
}

func blueprintPropertyProblems(key string, definition map[string]any) []string {
	where := fmt.Sprintf("property %q", key)
	var problems []string
	kind, ok := definition["type"]
	if !ok {
		problems = append(problems, where+" must set `type`")
	} else {
		problems = append(problems, blueprintEnumProblem(where, "type", kind, blueprintPropertyTypes)...)
	}
	problems = append(problems, blueprintOptionalEnum(where, definition, "format", blueprintPropertyFormat)...)
	problems = append(problems, blueprintOptionalEnum(where, definition, "dateFormat", blueprintDateFormats)...)
	problems = append(problems, blueprintOptionalEnum(where, definition, "spec", blueprintSpecs)...)
	problems = append(problems, blueprintOptionalString(where, definition, "title", 100)...)
	problems = append(problems, blueprintOptionalString(where, definition, "description", 0)...)
	problems = append(problems, blueprintOptionalString(where, definition, "icon", 0)...)
	problems = append(problems, blueprintOptionalBool(where, definition, "union")...)
	return problems
}

func blueprintRelationProblems(key string, definition map[string]any) []string {
	where := fmt.Sprintf("relation %q", key)
	problems := blueprintUnknownKeys(where, definition, "title", "target", "required", "many", "description", "type", "union")
	target, ok := definition["target"]
	switch name, isString := target.(string); {
	case !ok:
		problems = append(problems, where+" must set `target`")
	case !isString || blueprintTargetProblem(name) != "":
		problems = append(problems, where+" `target` must be a blueprint identifier: 1 to 100 characters from letters, digits, and `@_.+:\\/-`")
	}
	problems = append(problems, blueprintOptionalBool(where, definition, "required")...)
	problems = append(problems, blueprintOptionalBool(where, definition, "many")...)
	problems = append(problems, blueprintOptionalString(where, definition, "title", 100)...)
	problems = append(problems, blueprintOptionalString(where, definition, "description", 0)...)
	problems = append(problems, blueprintOptionalString(where, definition, "type", 0)...)
	problems = append(problems, blueprintOptionalBool(where, definition, "union")...)
	if union, _ := definition["union"].(bool); union {
		if many, _ := definition["many"].(bool); !many {
			problems = append(problems, where+" sets `union`, which requires `many` to be true")
		}
	}
	return problems
}

func blueprintTargetProblem(identifier string) string {
	if identifier == "." || identifier == ".." || len(identifier) == 0 || len(identifier) > 100 || !blueprintIDPattern.MatchString(identifier) {
		return "invalid"
	}
	return ""
}

func blueprintMirrorProblems(key string, definition map[string]any) []string {
	where := fmt.Sprintf("mirror property %q", key)
	problems := blueprintUnknownKeys(where, definition, "path", "title")
	path, ok := definition["path"]
	switch text, isString := path.(string); {
	case !ok:
		problems = append(problems, where+" must set `path`")
	case !isString || !blueprintMirrorPathPattern.MatchString(text):
		problems = append(problems, where+" `path` must be relation identifiers separated by dots that end in a property, such as `environment.region`")
	}
	return append(problems, blueprintOptionalString(where, definition, "title", 100)...)
}

func blueprintCalculationProblems(key string, definition map[string]any) []string {
	where := fmt.Sprintf("calculation property %q", key)
	problems := blueprintUnknownKeys(where, definition, "title", "description", "icon", "calculation", "type", "format",
		"labelConfig", "dateFormat", "spec", "specAuthentication", "colorized", "colors")
	if calculation, ok := definition["calculation"]; !ok {
		problems = append(problems, where+" must set `calculation`")
	} else if text, isString := calculation.(string); !isString || text == "" {
		problems = append(problems, where+" `calculation` must be a non-empty JQ expression")
	}
	if kind, ok := definition["type"]; !ok {
		problems = append(problems, where+" must set `type`")
	} else {
		problems = append(problems, blueprintEnumProblem(where, "type", kind, blueprintPropertyTypes)...)
	}
	problems = append(problems, blueprintOptionalEnum(where, definition, "format", blueprintCalculationFormat)...)
	problems = append(problems, blueprintOptionalEnum(where, definition, "dateFormat", blueprintDateFormats)...)
	problems = append(problems, blueprintOptionalEnum(where, definition, "spec", blueprintSpecs)...)
	problems = append(problems, blueprintOptionalString(where, definition, "title", 100)...)
	problems = append(problems, blueprintOptionalString(where, definition, "description", 0)...)
	problems = append(problems, blueprintOptionalString(where, definition, "icon", 0)...)
	problems = append(problems, blueprintOptionalBool(where, definition, "colorized")...)
	if colors, ok := definition["colors"].(map[string]any); ok {
		for _, name := range blueprintSortedKeys(colors) {
			problems = append(problems, blueprintEnumProblem(where+" colors", name, colors[name], blueprintColors)...)
		}
	}
	return problems
}

func blueprintOwnershipProblems(object map[string]any) []string {
	var problems []string
	kind, ok := object["type"].(string)
	if !ok || (kind != "Direct" && kind != "Inherited") {
		return []string{"ownership `type` must be `Direct` or `Inherited`"}
	}
	switch kind {
	case "Inherited":
		problems = append(problems, blueprintUnknownKeys("ownership", object, "type", "path", "title")...)
		if path, isString := object["path"].(string); !isString || path == "" {
			problems = append(problems, "ownership of type `Inherited` must set `path`, the relations that lead to the blueprint with `Direct` ownership")
		}
	default:
		rest := maps.Clone(object)
		if _, hasPath := rest["path"]; hasPath {
			problems = append(problems, "ownership of type `Direct` must not set `path`; only `Inherited` ownership has one")
			delete(rest, "path")
		}
		problems = append(problems, blueprintUnknownKeys("ownership", rest, "type", "title", "union")...)
		problems = append(problems, blueprintOptionalBool("ownership", object, "union")...)
	}
	return append(problems, blueprintOptionalString("ownership", object, "title", 100)...)
}

func blueprintChangelogProblems(object map[string]any) []string {
	kind, ok := object["type"].(string)
	if !ok || (kind != "WEBHOOK" && kind != "KAFKA") {
		return []string{"changelog destination `type` must be `WEBHOOK` or `KAFKA`"}
	}
	if kind == "KAFKA" {
		return blueprintUnknownKeys("changelog destination of type `KAFKA`", object, "type")
	}
	problems := blueprintUnknownKeys("changelog destination of type `WEBHOOK`", object, "type", "url", "agent")
	text, isString := object["url"].(string)
	if parsed, err := url.Parse(text); !isString || err != nil || parsed.Scheme == "" || parsed.Host == "" {
		problems = append(problems, "changelog destination of type `WEBHOOK` must set `url` to an absolute URL")
	}
	return append(problems, blueprintOptionalBool("changelog destination", object, "agent")...)
}

func blueprintUnknownKeys(where string, object map[string]any, allowed ...string) []string {
	var problems []string
	for _, key := range blueprintSortedKeys(object) {
		if !slices.Contains(allowed, key) {
			problems = append(problems, fmt.Sprintf("%s: `%s` is not a documented key; allowed keys are `%s`", where, key, strings.Join(allowed, "`, `")))
		}
	}
	return problems
}

func blueprintEnumProblem(where, field string, value any, allowed []string) []string {
	text, ok := value.(string)
	if !ok || !slices.Contains(allowed, text) {
		return []string{fmt.Sprintf("%s: `%s` must be one of `%s`", where, field, strings.Join(allowed, "`, `"))}
	}
	return nil
}

func blueprintOptionalEnum(where string, object map[string]any, field string, allowed []string) []string {
	value, ok := object[field]
	if !ok {
		return nil
	}
	return blueprintEnumProblem(where, field, value, allowed)
}

func blueprintOptionalString(where string, object map[string]any, field string, maxLength int) []string {
	value, ok := object[field]
	if !ok {
		return nil
	}
	text, isString := value.(string)
	if !isString {
		return []string{fmt.Sprintf("%s: `%s` must be a string", where, field)}
	}
	if maxLength > 0 && len([]rune(text)) > maxLength {
		return []string{fmt.Sprintf("%s: `%s` must be at most %d characters", where, field, maxLength)}
	}
	return nil
}

func blueprintOptionalBool(where string, object map[string]any, field string) []string {
	value, ok := object[field]
	if !ok {
		return nil
	}
	if _, isBool := value.(bool); !isBool {
		return []string{fmt.Sprintf("%s: `%s` must be true or false", where, field)}
	}
	return nil
}

func blueprintSortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
