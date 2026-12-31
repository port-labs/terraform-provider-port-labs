// SPDX-License-Identifier: MPL-2.0

package validate

import (
	"strings"
	"testing"
)

func TestBlueprintPermissionsPolicy_validation(t *testing.T) {
	t.Parallel()

	valid := map[string]string{
		"string rule":     `{"combinator":"and","rules":[{"property":"team","operator":"=","value":"x"}]}`,
		"empty rules":     `{"combinator":"or","rules":[]}`,
		"empty rule":      `{"combinator":"and","rules":[{"property":"p","operator":"isEmpty"}]}`,
		"expired rule":    `{"combinator":"and","rules":[{"property":"p","operator":"isExpired"}]}`,
		"number rule":     `{"combinator":"and","rules":[{"property":"p","operator":">=","value":3}]}`,
		"date rule":       `{"combinator":"and","rules":[{"property":"p","operator":"between","value":{"preset":"today"}}]}`,
		"user context":    `{"combinator":"and","rules":[{"property":{"property":"email","context":"user"},"operator":"=","value":"a"}]}`,
		"relation rule":   `{"combinator":"and","rules":[{"operator":"relatedTo","blueprint":"b","value":["x"],"direction":"upstream","required":true}]}`,
		"matchAny":        `{"combinator":"and","rules":[{"property":{"path":["rel"]},"operator":"matchAny","value":["a"]}]}`,
		"property schema": `{"combinator":"and","rules":[{"propertySchema":{"type":"string"},"operator":"=","value":"x"}]}`,
		"nested group":    `{"combinator":"and","rules":[{"combinator":"or","rules":[{"property":"p","operator":"in","value":["a","b"]}]}]}`,
	}
	for name, raw := range valid {
		if err := ValidateBlueprintPermissionsPolicy(raw); err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
		}
	}

	invalid := map[string]string{
		"not an object":        `[]`,
		"missing combinator":   `{"rules":[]}`,
		"missing rules":        `{"combinator":"and"}`,
		"bad combinator":       `{"combinator":"xor","rules":[]}`,
		"extra top key":        `{"combinator":"and","rules":[],"other":1}`,
		"rules not array":      `{"combinator":"and","rules":{}}`,
		"unknown operator":     `{"combinator":"and","rules":[{"property":"p","operator":"~","value":"x"}]}`,
		"missing value":        `{"combinator":"and","rules":[{"property":"p","operator":"="}]}`,
		"extra rule key":       `{"combinator":"and","rules":[{"property":"p","operator":"=","value":"x","extra":1}]}`,
		"empty rule value key": `{"combinator":"and","rules":[{"property":"p","operator":"isEmpty","value":"x"}]}`,
		"relation no target":   `{"combinator":"and","rules":[{"operator":"relatedTo","value":"x"}]}`,
		"relation direction":   `{"combinator":"and","rules":[{"operator":"relatedTo","blueprint":"b","value":"x","direction":"sideways"}]}`,
		"bad user context":     `{"combinator":"and","rules":[{"property":{"property":"e","context":"nobody"},"operator":"=","value":"a"}]}`,
		"schema operator":      `{"combinator":"and","rules":[{"propertySchema":{"type":"string"},"operator":"in","value":"x"}]}`,
		"nested bad":           `{"combinator":"and","rules":[{"combinator":"or"}]}`,
		"rule not object":      `{"combinator":"and","rules":["x"]}`,
	}
	for name, raw := range invalid {
		if err := ValidateBlueprintPermissionsPolicy(raw); err == nil {
			t.Errorf("%s: expected an error for %s", name, raw)
		}
	}

	if err := ValidateBlueprintPermissionsPolicy(`{not json`); err != nil {
		t.Errorf("malformed JSON is left to the jsontypes check, got %v", err)
	}
}

func TestBlueprintPermissionsKey_validation(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"example_property", "a-b=c@d", "A1"} {
		if err := ValidateBlueprintPermissionsKey(key); err != nil {
			t.Errorf("%q: unexpected error %v", key, err)
		}
	}
	if err := ValidateBlueprintPermissionsKey("$icon"); err == nil || !strings.Contains(err.Error(), "update_metadata_properties") {
		t.Errorf("a $ key must name update_metadata_properties, got %v", err)
	}
	for _, key := range []string{"", "has space", "with.dot", "with/slash", strings.Repeat("a", 101)} {
		if err := ValidateBlueprintPermissionsKey(key); err == nil {
			t.Errorf("%q: expected an error", key)
		}
	}
}

func TestBlueprintPermissionsImportID_validation(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"service", "team:platform/service", "a.b+c@d_e-f"} {
		if err := ValidateBlueprintPermissionsImportID(id); err != nil {
			t.Errorf("%q: unexpected error %v", id, err)
		}
	}
	for _, id := range []string{".", "..", "a,b", "has space", strings.Repeat("a", 101)} {
		if err := ValidateBlueprintPermissionsImportID(id); err == nil || !strings.Contains(err.Error(), "expected the blueprint identifier") {
			t.Errorf("%q: expected an error stating the format, got %v", id, err)
		}
	}
}
