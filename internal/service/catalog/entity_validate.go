// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

const (
	entityBlueprintMaxLength  = 100
	entityIdentifierMaxLength = 1000
	entityKeyMaxLength        = 100
)

// The grammars are Port's (OpenAPI spec): letters of any script, ASCII digits and the listed punctuation.
// The ".", ".." exclusion is checked separately because RE2 has no lookahead.
var (
	entityBlueprintPattern  = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/-]+$`)
	entityIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/='-]+$`)
	entityKeyPattern        = regexp.MustCompile(`^[A-Za-z0-9@_=\-]+$`)
)

// entitySystemBlueprintOwner names the resource that owns the records of a system blueprint.
func entitySystemBlueprintOwner(blueprint string) string {
	switch blueprint {
	case "_team", "_user":
		return "port_team"
	case "_scorecard", "_rule", "_rule_result":
		return "port_scorecard"
	default:
		return ""
	}
}

// entityBlueprintProblem returns why value is not a blueprint identifier port_entity may manage, or "".
func entityBlueprintProblem(value string, allowSystem bool) string {
	switch n := utf8.RuneCountInString(value); {
	case n == 0:
		return "A blueprint identifier must not be empty."
	case n > entityBlueprintMaxLength:
		return fmt.Sprintf("A blueprint identifier has at most %d characters, got %d.", entityBlueprintMaxLength, n)
	}
	if value == "." || value == ".." {
		return "A blueprint identifier must not be \".\" or \"..\"."
	}
	if !entityBlueprintPattern.MatchString(value) {
		return fmt.Sprintf("Blueprint identifier %q may contain only letters, the digits 0 to 9 and the characters @ _ . + : \\ / -.", value)
	}
	if !allowSystem && strings.HasPrefix(value, "_") {
		if owner := entitySystemBlueprintOwner(value); owner != "" {
			return fmt.Sprintf("Blueprint %q is a system blueprint whose records are managed by the %s resource; port_entity cannot manage them.", value, owner)
		}
		return fmt.Sprintf("Blueprint %q is a system blueprint, managed by Port; port_entity cannot manage its entities.", value)
	}
	return ""
}

// entityIdentifierProblem returns why value is not an entity identifier, or "".
func entityIdentifierProblem(value string) string {
	switch n := utf8.RuneCountInString(value); {
	case n == 0:
		return "An entity identifier must not be empty."
	case n > entityIdentifierMaxLength:
		return fmt.Sprintf("An entity identifier has at most %d characters, got %d.", entityIdentifierMaxLength, n)
	}
	if value == "." || value == ".." {
		return "An entity identifier must not be \".\" or \"..\"."
	}
	if !entityIdentifierPattern.MatchString(value) {
		return fmt.Sprintf("Entity identifier %q may contain only letters, the digits 0 to 9 and the characters @ _ . + : \\ / = ' -.", value)
	}
	return ""
}

// EntityBlueprint validates a blueprint identifier. System blueprints (leading underscore) are refused
// unless AllowSystem is set (a data source only reads).
type EntityBlueprint struct{ AllowSystem bool }

var _ validator.String = EntityBlueprint{}

func (v EntityBlueprint) Description(_ context.Context) string {
	return "Blueprint identifier of 1 to 100 characters; system blueprints are refused unless only read."
}

func (v EntityBlueprint) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v EntityBlueprint) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if problem := entityBlueprintProblem(req.ConfigValue.ValueString(), v.AllowSystem); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid blueprint identifier", problem)
	}
}

// EntityIdentifier validates an entity identifier.
type EntityIdentifier struct{}

var _ validator.String = EntityIdentifier{}

func (v EntityIdentifier) Description(_ context.Context) string {
	return "Entity identifier of 1 to 1000 characters."
}

func (v EntityIdentifier) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v EntityIdentifier) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if problem := entityIdentifierProblem(req.ConfigValue.ValueString()); problem != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid entity identifier", problem)
	}
}

// EntityJSONObject validates the JSON document of properties (Relations false) or relations (Relations true).
// A document that is not valid JSON is reported by the attribute type, so it is skipped here.
type EntityJSONObject struct{ Relations bool }

var _ validator.String = EntityJSONObject{}

func (v EntityJSONObject) Description(_ context.Context) string {
	if v.Relations {
		return "JSON object of relations: each value is a target identifier or a list of them."
	}
	return "JSON object of property values without null values."
}

func (v EntityJSONObject) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v EntityJSONObject) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, problem := range entityJSONProblems(req.ConfigValue.ValueString(), v.Relations) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid entity JSON", problem)
	}
}

// entityJSONProblems lists everything wrong with a properties or relations document, in key order.
func entityJSONProblems(text string, relations bool) []string {
	kind := "property"
	if relations {
		kind = "relation"
	}
	if !json.Valid([]byte(text)) {
		return nil
	}
	if !strings.HasPrefix(strings.TrimSpace(text), "{") {
		return []string{fmt.Sprintf("The %ss document must be a JSON object keyed by %s identifier.", kind, kind)}
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &object); err != nil {
		return nil
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var problems []string
	for _, key := range keys {
		if n := utf8.RuneCountInString(key); n < 1 || n > entityKeyMaxLength || !entityKeyPattern.MatchString(key) {
			problems = append(problems, fmt.Sprintf("Key %q is not a valid %s identifier: use 1 to %d characters from letters, digits and @ _ = -.", key, kind, entityKeyMaxLength))
			continue
		}
		value := bytes.TrimSpace(object[key])
		if bytes.Equal(value, []byte("null")) {
			problems = append(problems, fmt.Sprintf("Key %q is null: omit the key to remove it; null values are rejected.", key))
			continue
		}
		if relations {
			if problem := entityRelationValueProblem(key, value); problem != "" {
				problems = append(problems, problem)
			}
		}
	}
	return problems
}

// entityRelationValueProblem checks one relation value: a target identifier or a list of them.
func entityRelationValueProblem(key string, value []byte) string {
	switch value[0] {
	case '"':
		var target string
		if err := json.Unmarshal(value, &target); err != nil {
			return fmt.Sprintf("Relation %q is not a valid JSON string.", key)
		}
		if problem := entityIdentifierProblem(target); problem != "" {
			return fmt.Sprintf("Relation %q: %s", key, problem)
		}
	case '[':
		var targets []json.RawMessage
		if err := json.Unmarshal(value, &targets); err != nil {
			return fmt.Sprintf("Relation %q is not a valid JSON list.", key)
		}
		for _, raw := range targets {
			var target string
			if json.Unmarshal(raw, &target) != nil {
				return fmt.Sprintf("Relation %q: every list item must be a target entity identifier string.", key)
			}
			if problem := entityIdentifierProblem(target); problem != "" {
				return fmt.Sprintf("Relation %q: %s", key, problem)
			}
		}
	case '{':
		return fmt.Sprintf("Relation %q is an object: query objects are not supported; give a target identifier or a list of them.", key)
	default:
		return fmt.Sprintf("Relation %q must be a target entity identifier or a list of them.", key)
	}
	return ""
}

// entityParseImportID splits "<blueprint>,<identifier>" on the first comma (a comma is in neither grammar).
func entityParseImportID(id string) (blueprint, identifier string, err error) {
	const forms = "use the resource identity (blueprint and identifier) or the import ID \"<blueprint>,<identifier>\""
	blueprint, identifier, found := strings.Cut(id, ",")
	if !found || blueprint == "" || identifier == "" {
		return "", "", fmt.Errorf("invalid import ID %q: %s", id, forms)
	}
	if problem := entityBlueprintProblem(blueprint, false); problem != "" {
		return "", "", fmt.Errorf("invalid import ID %q: %s (%s)", id, problem, forms)
	}
	if problem := entityIdentifierProblem(identifier); problem != "" {
		return "", "", fmt.Errorf("invalid import ID %q: %s (%s)", id, problem, forms)
	}
	return blueprint, identifier, nil
}
