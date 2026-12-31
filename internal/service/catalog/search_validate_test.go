// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func searchValidateRules(t *testing.T, value types.String) []string {
	t.Helper()
	var resp validator.StringResponse
	searchRulesValidator{}.ValidateString(context.Background(), validator.StringRequest{
		Path:        path.Root("rules"),
		ConfigValue: value,
	}, &resp)
	var out []string
	for _, d := range resp.Diagnostics.Errors() {
		if d.Summary() != "Invalid search rules" {
			t.Errorf("unexpected summary %q", d.Summary())
		}
		out = append(out, d.Detail())
	}
	return out
}

func TestSearchRulesValidator_Accepts(t *testing.T) {
	tests := map[string]string{
		"empty list":                      `[]`,
		"date range":                      `[{"property":"createdAt","operator":"between","value":{"from":"2024-01-01T00:00:00Z","to":"2024-02-01T00:00:00Z"}}]`,
		"date preset":                     `[{"property":"createdAt","operator":"notBetween","value":{"preset":"lastWeek"}}]`,
		"date equals":                     `[{"property":"createdAt","operator":"=","value":{"preset":"today"}}]`,
		"empty rule":                      `[{"property":"owner","operator":"isEmpty"}]`,
		"number":                          `[{"property":"count","operator":">","value":3}]`,
		"number date-time":                `[{"property":"createdAt","operator":"<=","value":"2024-01-01T00:00:00Z"}]`,
		"expired":                         `[{"property":"expiry","operator":"isNotExpired"}]`,
		"string value":                    `[{"property":"$blueprint","operator":"=","value":"service"}]`,
		"string number":                   `[{"property":"count","operator":"!=","value":3}]`,
		"string bool":                     `[{"property":"enabled","operator":"=","value":true}]`,
		"string null":                     `[{"property":"name","operator":"=","value":null}]`,
		"string array":                    `[{"property":"tier","operator":"in","value":["a","b"]}]`,
		"user context value":              `[{"property":"$team","operator":"containsAny","value":{"property":"teams","context":"userTeams"}}]`,
		"user context property":           `[{"property":{"property":"owner","context":"user"},"operator":"=","value":"a"}]`,
		"relation":                        `[{"operator":"relatedTo","blueprint":"team","value":"platform","direction":"upstream","required":true}]`,
		"relation array":                  `[{"operator":"relatedTo","blueprint":"team","value":["a","b"]}]`,
		"property schema":                 `[{"operator":"=","propertySchema":{"type":"string","format":"url"}}]`,
		"property schema value":           `[{"operator":"contains","propertySchema":{"type":"array","items":{"type":"string"}},"value":"x"}]`,
		"matchAny":                        `[{"property":"$identifier","operator":"matchAny","value":["a","b"]}]`,
		"matchAny path":                   `[{"property":{"path":["team",{"relation":"parent","maxHops":3}],"fromBlueprint":"service"},"operator":"matchAny","value":["x"]}]`,
		"user context extra key":          `[{"property":{"property":"$team","context":"user","x":1},"operator":"=","value":"a"}]`,
		"property schema items extra key": `[{"operator":"contains","propertySchema":{"type":"array","items":{"type":"string","enum":["a"]}},"value":"x"}]`,
		"matchAny path element extra key": `[{"property":{"path":[{"relation":"parent","maxHops":2,"x":1}]},"operator":"matchAny","value":["x"]}]`,
		"nested group two levels":         `[{"combinator":"or","rules":[{"combinator":"and","rules":[{"property":"a","operator":"=","value":"b"}]},{"property":"c","operator":"isEmpty"}]}]`,
	}
	for name, rules := range tests {
		t.Run(name, func(t *testing.T) {
			if problems := searchValidateRules(t, types.StringValue(rules)); len(problems) != 0 {
				t.Errorf("rules %s rejected: %v", rules, problems)
			}
		})
	}
}

func TestSearchRulesValidator_Rejects(t *testing.T) {
	tests := []struct {
		name  string
		rules string
		want  string
	}{
		{"object instead of array", `{}`, "JSON array"},
		{"number element", `[1]`, "rules[0]: a rule must be a JSON object"},
		{"unknown operator", `[{"property":"a","operator":"like","value":"b"}]`, `rules[0]: unknown operator "like"`},
		{"missing operator", `[{"property":"a","value":"b"}]`, `missing required key "operator"`},
		{"string rule without value", `[{"property":"a","operator":"="}]`, `rules[0]: missing required key "value"`},
		{"string rule with extra key", `[{"property":"a","operator":"=","value":"b","foo":1}]`, `rules[0]: unexpected key "foo"`},
		{"nested array value", `[{"property":"a","operator":"in","value":[["x"]]}]`, "rules[0].value[0]"},
		{"relation without blueprint", `[{"operator":"relatedTo","value":"a"}]`, `missing required key "blueprint"`},
		{"bad direction", `[{"operator":"relatedTo","blueprint":"b","value":"a","direction":"sideways"}]`, "rules[0].direction"},
		{"bad required", `[{"operator":"relatedTo","blueprint":"b","value":"a","required":"yes"}]`, "rules[0].required"},
		{"empty with value", `[{"property":"a","operator":"isEmpty","value":"x"}]`, `unexpected key "value"`},
		{"number with a bool", `[{"property":"a","operator":">","value":true}]`, "rules[0].value"},
		{"property schema without type", `[{"operator":"=","propertySchema":{"format":"url"}}]`, `missing required key "type"`},
		{"matchAny with empty path", `[{"property":{"path":[]},"operator":"matchAny","value":["a"]}]`, "at least one element"},
		{"matchAny maxHops out of range", `[{"property":{"path":[{"relation":"p","maxHops":99}]},"operator":"matchAny","value":["a"]}]`, "maxHops"},
		{"bad user context", `[{"property":{"property":"a","context":"nobody"},"operator":"=","value":"b"}]`, "context must be"},
		{"property schema with extra key", `[{"operator":"=","propertySchema":{"type":"string","x":1}}]`, `unexpected key "x"`},
		{"matchAny path object with extra key", `[{"property":{"path":["a"],"x":1},"operator":"matchAny","value":["a"]}]`, `unexpected key "x"`},
		{"user context org", `[{"property":{"property":"a","context":"org"},"operator":"=","value":"b"}]`, "context must be"},
		{"matchAny maxHops zero", `[{"property":{"path":[{"relation":"p","maxHops":0}]},"operator":"matchAny","value":["a"]}]`, "maxHops"},
		{"matchAny maxHops sixteen", `[{"property":{"path":[{"relation":"p","maxHops":16}]},"operator":"matchAny","value":["a"]}]`, "maxHops"},
		{"property schema items without type", `[{"operator":"contains","propertySchema":{"type":"array","items":{"format":"url"}},"value":"x"}]`, `missing required key "type"`},
		{"empty rule with user context property", `[{"property":{"property":"a","context":"user"},"operator":"isEmpty"}]`, "rules[0].property"},
		{"group with bad combinator", `[{"combinator":"xor","rules":[]}]`, `combinator must be "and" or "or"`},
		{"group without rules", `[{"combinator":"and"}]`, `missing required key "rules"`},
		{"group without combinator", `[{"rules":[]}]`, `missing required key "combinator"`},
		{"group with extra key", `[{"combinator":"and","rules":[],"x":1}]`, `unexpected key "x"`},
		{"group rules not an array", `[{"combinator":"and","rules":{}}]`, "rules[0].rules: must be a JSON array"},
		{"invalid rule in nested group", `[{"combinator":"and","rules":[{"property":"a","operator":"=","value":"b"},{"property":"a","operator":"nope","value":"b"}]}]`, "rules[0].rules[1]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := searchValidateRules(t, types.StringValue(tt.rules))
			if len(problems) == 0 {
				t.Fatalf("rules %s accepted", tt.rules)
			}
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %v lack %q", problems, tt.want)
			}
		})
	}
}

func TestSearchRulesValidator_SkipsNullAndUnknown(t *testing.T) {
	for _, value := range []types.String{types.StringNull(), types.StringUnknown()} {
		if problems := searchValidateRules(t, value); len(problems) != 0 {
			t.Errorf("value %v produced %v", value, problems)
		}
	}
}

func TestSearchRulesIsArray(t *testing.T) {
	for raw, want := range map[string]bool{`[]`: true, " [1]": true, `{}`: false, "": false, "[1": false, "null": false} {
		if got := searchRulesIsArray(raw); got != want {
			t.Errorf("searchRulesIsArray(%q) = %v, want %v", raw, got, want)
		}
	}
}

func searchTestSchema(t *testing.T) dschema.Schema {
	t.Helper()
	var resp datasource.SchemaResponse
	(&searchDataSource{}).Schema(context.Background(), datasource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func TestSearchSchemaValidators(t *testing.T) {
	schema := searchTestSchema(t)

	combinator := schema.Attributes["combinator"].(dschema.StringAttribute)
	for value, valid := range map[string]bool{"and": true, "or": true, "AND": false, "xor": false, "": false} {
		var resp validator.StringResponse
		for _, v := range combinator.Validators {
			v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("combinator"), ConfigValue: types.StringValue(value)}, &resp)
		}
		if resp.Diagnostics.HasError() == valid {
			t.Errorf("combinator %q: valid = %v, diagnostics = %v", value, valid, resp.Diagnostics)
		}
	}

	for _, name := range []string{"include", "exclude"} {
		attribute := schema.Attributes[name].(dschema.ListAttribute)
		for label, elements := range map[string][]string{"one element": {"identifier"}, "two elements": {"a", "properties.b"}, "empty list": {}, "empty element": {""}, "empty among others": {"a", ""}} {
			valid := label == "one element" || label == "two elements"
			list, diags := types.ListValueFrom(context.Background(), types.StringType, elements)
			if diags.HasError() {
				t.Fatalf("building list: %v", diags)
			}
			var resp validator.ListResponse
			for _, v := range attribute.Validators {
				v.ValidateList(context.Background(), validator.ListRequest{Path: path.Root(name), ConfigValue: list}, &resp)
			}
			if resp.Diagnostics.HasError() == valid {
				t.Errorf("%s %s: valid = %v, diagnostics = %v", name, label, valid, resp.Diagnostics)
			}
		}
	}
}

func TestSearchSchemaShape(t *testing.T) {
	schema := searchTestSchema(t)
	for _, name := range []string{"combinator", "rules"} {
		if !schema.Attributes[name].IsRequired() {
			t.Errorf("%s must be Required", name)
		}
	}
	for _, name := range []string{"include", "exclude", "exclude_calculated_properties", "attach_title_to_relation"} {
		attribute := schema.Attributes[name]
		if !attribute.IsOptional() || attribute.IsComputed() {
			t.Errorf("%s must be Optional and not Computed (no provider default)", name)
		}
	}
	for _, name := range []string{"entities", "matching_blueprints"} {
		if attribute := schema.Attributes[name]; !attribute.IsComputed() || attribute.IsOptional() || attribute.IsRequired() {
			t.Errorf("%s must be Computed only", name)
		}
	}
	for _, name := range []string{"id", "query"} {
		if _, ok := schema.Attributes[name]; ok {
			t.Errorf("attribute %s must not exist", name)
		}
	}
}
