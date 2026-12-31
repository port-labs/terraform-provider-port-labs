// SPDX-License-Identifier: MPL-2.0

package catalog

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestEntityValidators(t *testing.T) {
	multibyte := func(n int) string { return strings.Repeat("é", n) }
	for _, tc := range []struct {
		name  string
		value string
		ok    bool
	}{
		{"colon", "a:b", true}, {"slash", "a/b", true}, {"letter", "é", true}, {"max length multibyte", multibyte(100), true},
		{"dot", ".", false}, {"dotdot", "..", false}, {"comma", "a,b", false}, {"space", "a b", false},
		{"arabic digits", "١٢", false}, {"101 runes", multibyte(101), false}, {"empty", "", false}, {"quote", "x'y", false},
	} {
		if got := entityBlueprintProblem(tc.value, false) == ""; got != tc.ok {
			t.Errorf("blueprint %s (%q): valid = %t, want %t", tc.name, tc.value, got, tc.ok)
		}
	}
	for _, tc := range []struct {
		name  string
		value string
		ok    bool
	}{
		{"quote and equals", "x'y=", true}, {"slash and colon", "x/y:z=1", true}, {"max length multibyte", multibyte(1000), true},
		{"dot", ".", false}, {"dotdot", "..", false}, {"comma", "a,b", false}, {"arabic digits", "١٢", false},
		{"1001 runes", multibyte(1001), false}, {"empty", "", false},
	} {
		if got := entityIdentifierProblem(tc.value) == ""; got != tc.ok {
			t.Errorf("identifier %s (%q): valid = %t, want %t", tc.name, tc.value, got, tc.ok)
		}
	}

	for _, tc := range []struct {
		blueprint string
		want      string
	}{
		{"_team", "port_team"}, {"_user", "port_team"}, {"_scorecard", "port_scorecard"}, {"_rule", "port_scorecard"},
		{"_rule_result", "port_scorecard"}, {"_custom", "system blueprint"},
	} {
		if problem := entityBlueprintProblem(tc.blueprint, false); !strings.Contains(problem, tc.want) {
			t.Errorf("%s: %q must name %q", tc.blueprint, problem, tc.want)
		}
		if problem := entityBlueprintProblem(tc.blueprint, true); problem != "" {
			t.Errorf("%s is readable by the data source, got %q", tc.blueprint, problem)
		}
	}
	if entityBlueprintProblem("team_", false) != "" {
		t.Error("only a leading underscore marks a system blueprint")
	}

	// The validators skip null and unknown values and report on the attribute.
	ctx := context.Background()
	for _, v := range []validator.String{EntityBlueprint{}, EntityIdentifier{}, EntityJSONObject{}} {
		for _, value := range []types.String{types.StringNull(), types.StringUnknown()} {
			resp := &validator.StringResponse{}
			v.ValidateString(ctx, validator.StringRequest{ConfigValue: value}, resp)
			if resp.Diagnostics.HasError() {
				t.Errorf("%T validated %v", v, value)
			}
		}
	}
	resp := &validator.StringResponse{}
	EntityBlueprint{}.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue("_team")}, resp)
	if !resp.Diagnostics.HasError() {
		t.Error("EntityBlueprint accepted _team")
	}
}

func TestEntityJSONValidators(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
		relations        bool
	}{
		{name: "null value", text: `{"a":null}`, want: "a"},
		{name: "list is not an object", text: "[]", want: "JSON object"},
		{name: "string is not an object", text: `"x"`, want: "JSON object"},
		{name: "bad key", text: `{"a.b":1}`, want: "a.b"},
		{name: "empty key", text: `{"":1}`, want: "valid property identifier"},
		{name: "relation null", text: `{"r":null}`, want: "r", relations: true},
		{name: "relation query object", text: `{"r":{"combinator":"and"}}`, want: "query objects", relations: true},
		{name: "relation number", text: `{"r":1}`, want: "target entity identifier", relations: true},
		{name: "relation bad identifier in list", text: `{"r":["ok","a,b"]}`, want: "a,b", relations: true},
		{name: "relation list of numbers", text: `{"r":[1]}`, want: "identifier string", relations: true},
		{name: "relation empty identifier", text: `{"r":""}`, want: "must not be empty", relations: true},
	} {
		problems := entityJSONProblems(tc.text, tc.relations)
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), tc.want) {
			t.Errorf("%s: problems = %v, want one mentioning %q", tc.name, problems, tc.want)
		}
	}
	for _, tc := range []struct {
		name, text string
		relations  bool
	}{
		{"nested null", `{"o":{"k":null}}`, false},
		{"empty object", "{}", false},
		{"list value", `{"tags":[],"n":1.5,"s":"x"}`, false},
		{"relations", `{"r":"e1","m":["e2"],"e":[]}`, true},
		{"not json is the type's job", "{not json", false},
	} {
		if problems := entityJSONProblems(tc.text, tc.relations); len(problems) != 0 {
			t.Errorf("%s: unexpected problems %v", tc.name, problems)
		}
	}
	ctx := context.Background()
	resp := &validator.StringResponse{}
	EntityJSONObject{}.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue(`{"a":null}`)}, resp)
	if !resp.Diagnostics.HasError() {
		t.Error("the validator accepted a null property")
	}
}

func TestEntityImportID(t *testing.T) {
	for _, tc := range []struct {
		id, blueprint, identifier string
	}{
		{"bp,id", "bp", "id"},
		{"a:b,c/d:e", "a:b", "c/d:e"},
	} {
		bp, id, err := entityParseImportID(tc.id)
		if err != nil || bp != tc.blueprint || id != tc.identifier {
			t.Errorf("%q = %q, %q, %v", tc.id, bp, id, err)
		}
	}
	for _, id := range []string{"bp,id,x", "bp:id", ",id", "bp,", "_team,x", "", "a b,c"} {
		_, _, err := entityParseImportID(id)
		if err == nil {
			t.Errorf("%q was accepted", id)
			continue
		}
		if !strings.Contains(err.Error(), "<blueprint>,<identifier>") || !strings.Contains(err.Error(), "resource identity") {
			t.Errorf("%q: the error must name both accepted forms: %v", id, err)
		}
	}
}
