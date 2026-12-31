// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var (
	// scorecardGroupIdentifierPattern is the spec grammar of group, scorecard and blueprint identifiers. The spec
	// pattern also rejects "." and ".." with a lookahead that RE2 lacks; scorecardGroupIdentifierProblem does it.
	scorecardGroupIdentifierPattern = regexp.MustCompile(`^[\p{L}0-9@_.+:\\/='-]+$`)
	// scorecardGroupKeyPattern is the spec grammar of rule identifiers and of property and relation keys.
	scorecardGroupKeyPattern = regexp.MustCompile(`^[A-Za-z0-9@_=\\-]+$`)
)

const (
	scorecardGroupIdentifierMaxLength = 100
	scorecardGroupTeamRelationKey     = "$team"
)

// scorecardGroupIdentifierProblem returns why s is not a valid group identifier, or "" when it is valid.
func scorecardGroupIdentifierProblem(s string) string {
	switch {
	case s == "":
		return "must not be empty"
	case utf8.RuneCountInString(s) > scorecardGroupIdentifierMaxLength:
		return fmt.Sprintf("must be at most %d characters long", scorecardGroupIdentifierMaxLength)
	case s == "." || s == "..":
		return "must not be \".\" or \"..\""
	case !scorecardGroupIdentifierPattern.MatchString(s):
		return "may contain only letters, digits and the characters @ _ . + : \\ / = ' -"
	}
	return ""
}

// scorecardGroupIdentifierValidators validate a group, blueprint or scorecard identifier.
func scorecardGroupIdentifierValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthBetween(1, scorecardGroupIdentifierMaxLength),
		stringvalidator.RegexMatches(scorecardGroupIdentifierPattern,
			"must contain only letters, digits and the characters @ _ . + : \\ / = ' -"),
		stringvalidator.NoneOf(".", ".."),
	}
}

// scorecardGroupRuleIdentifierValidators validate a rule identifier.
func scorecardGroupRuleIdentifierValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthBetween(1, scorecardGroupIdentifierMaxLength),
		stringvalidator.RegexMatches(scorecardGroupKeyPattern,
			"must contain only letters, digits and the characters @ _ = \\ -"),
	}
}

// scorecardGroupJSONMapValidator validates a JSON string that must hold an object of properties or relations.
type scorecardGroupJSONMapValidator struct {
	// Relations makes the values relation targets and allows the "$team" key.
	Relations bool
	// Forbidden is a key Port manages itself ("group" or "scorecard").
	Forbidden string
}

func (v scorecardGroupJSONMapValidator) Description(_ context.Context) string {
	if v.Relations {
		return "JSON object whose keys are relation identifiers or $team and whose values are an identifier, a list of identifiers or null"
	}
	return "JSON object whose keys are property identifiers"
}

func (v scorecardGroupJSONMapValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v scorecardGroupJSONMapValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	text := req.ConfigValue.ValueString()
	if !json.Valid([]byte(text)) {
		return // jsontypes.Normalized reports invalid JSON first
	}
	decoded, err := decodeScorecardGroupJSON(text)
	if err != nil {
		return
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON object",
			"The value must be a JSON object, for example jsonencode({ key = \"value\" }).")
		return
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if v.Forbidden != "" && key == v.Forbidden {
			resp.Diagnostics.AddAttributeError(req.Path, "Key managed by Port",
				fmt.Sprintf("The key %q is managed by Port and cannot be set here.", key))
			continue
		}
		keyAllowed := scorecardGroupKeyPattern.MatchString(key) || (v.Relations && key == scorecardGroupTeamRelationKey)
		if !keyAllowed {
			allowed := "letters, digits and the characters @ _ = \\ -"
			if v.Relations {
				allowed += ", or exactly $team"
			}
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid key",
				fmt.Sprintf("The key %q is not allowed. Keys may contain only %s.", key, allowed))
			continue
		}
		if v.Relations && !scorecardGroupRelationValueOK(object[key]) {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid relation value",
				fmt.Sprintf("The value of %q must be an identifier, a list of identifiers or null.", key))
		}
	}
}

func scorecardGroupRelationValueOK(value any) bool {
	switch typed := value.(type) {
	case nil, string:
		return true
	case []any:
		for _, item := range typed {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func decodeScorecardGroupJSON(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var out any
	if err := decoder.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// scorecardGroupJSONSemanticallyEqual reports whether two JSON documents hold the same data, ignoring key order and
// whitespace.
func scorecardGroupJSONSemanticallyEqual(a, b []byte) bool {
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return bytes.Equal(a, b)
	}
	leftBytes, leftErr := json.Marshal(left)
	rightBytes, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return bytes.Equal(leftBytes, rightBytes)
}
