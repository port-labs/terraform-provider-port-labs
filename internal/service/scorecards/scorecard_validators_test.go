// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestScorecardIdentifierGrammars(t *testing.T) {
	long := strings.Repeat("a", 100)
	cases := []struct {
		name  string
		check func(string) bool
		value string
		valid bool
	}{
		{"blueprint with slash colon and backslash", scorecardValidBlueprint, "a/b:c\\d", true},
		{"blueprint of 100 characters", scorecardValidBlueprint, long, true},
		{"blueprint of 101 characters", scorecardValidBlueprint, long + "a", false},
		{"blueprint with a comma", scorecardValidBlueprint, "a,b", false},
		{"blueprint with an equals sign", scorecardValidBlueprint, "a=b", false},
		{"blueprint with an apostrophe", scorecardValidBlueprint, "a'b", false},
		{"blueprint dot", scorecardValidBlueprint, ".", false},
		{"blueprint dot dot", scorecardValidBlueprint, "..", false},
		{"blueprint empty", scorecardValidBlueprint, "", false},
		{"blueprint with unicode letters", scorecardValidBlueprint, "dienstleistungen-é", true},
		{"scorecard with equals and apostrophe", scorecardValidIdentifier, "a=b'c:d/e\\f", true},
		{"scorecard of 100 characters", scorecardValidIdentifier, long, true},
		{"scorecard of 101 characters", scorecardValidIdentifier, long + "a", false},
		{"scorecard with a comma", scorecardValidIdentifier, "a,b", false},
		{"scorecard with a space", scorecardValidIdentifier, "a b", false},
		{"scorecard dot dot", scorecardValidIdentifier, "..", false},
		{"scorecard three dots", scorecardValidIdentifier, "...", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.check(tc.value); got != tc.valid {
				t.Fatalf("%q valid = %t, want %t", tc.value, got, tc.valid)
			}
		})
	}
}

func scorecardRunStringValidator(v validator.String, value types.String) diag.Diagnostics {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: value}, resp)
	return resp.Diagnostics
}

func TestScorecardRuleIdentifierAcceptsBackslash(t *testing.T) {
	for value, valid := range map[string]bool{
		"owner":                  true,
		"a\\b":                   true,
		"a-b":                    true,
		"a@b_c=d":                true,
		strings.Repeat("a", 100): true,
		strings.Repeat("a", 101): false,
		"a b":                    false,
		"a/b":                    false,
		"a:b":                    false,
		"":                       false,
	} {
		diags := scorecardRunStringValidator(scorecardRuleIdentifierValidator{}, types.StringValue(value))
		if diags.HasError() == valid {
			t.Errorf("rule identifier %q: valid = %t, diagnostics %v", value, valid, diags)
		}
	}
}

func TestScorecardValidatorsIgnoreNullAndUnknown(t *testing.T) {
	for _, v := range []validator.String{
		scorecardBlueprintValidator{}, scorecardIdentifierValidator{}, scorecardRuleIdentifierValidator{},
		scorecardCustomFieldsValidator{}, scorecardCustomFieldsValidator{relations: true, reserved: "group"},
	} {
		for _, value := range []types.String{types.StringNull(), types.StringUnknown()} {
			if diags := scorecardRunStringValidator(v, value); len(diags) != 0 {
				t.Errorf("%T on %v: %v", v, value, diags)
			}
		}
	}
	resp := &validator.ListResponse{}
	for _, value := range []types.List{types.ListNull(jsontypes.NormalizedType{}), types.ListUnknown(jsontypes.NormalizedType{})} {
		scorecardConditionsValidator{}.ValidateList(context.Background(), validator.ListRequest{ConfigValue: value}, resp)
	}
	element, _ := types.ListValue(jsontypes.NormalizedType{}, []attr.Value{jsontypes.NewNormalizedUnknown(), jsontypes.NewNormalizedNull()})
	scorecardConditionsValidator{}.ValidateList(context.Background(), validator.ListRequest{ConfigValue: element}, resp)
	if len(resp.Diagnostics) != 0 {
		t.Errorf("null and unknown conditions must not be rejected: %v", resp.Diagnostics)
	}
}

func TestScorecardConditionVariants(t *testing.T) {
	cases := []struct {
		name, condition string
		valid           bool
	}{
		{"property is empty", `{"property":"x","operator":"isEmpty"}`, true},
		{"relation is not empty with not", `{"relation":"owner","operator":"isNotEmpty","not":true}`, true},
		{"string comparison", `{"property":"x","operator":"contains","value":"a"}`, true},
		{"number comparison", `{"property":"x","operator":">=","value":80}`, true},
		{"boolean comparison", `{"property":"x","operator":"=","value":true}`, true},
		{"list comparison", `{"property":"x","operator":"=","value":["a","b"]}`, true},
		{"relation comparison", `{"relation":"r","operator":"!=","value":"a"}`, true},
		{"containsAny", `{"property":"x","operator":"containsAny","value":["a"]}`, true},
		{"in on a relation", `{"relation":"r","operator":"in","value":["a"]}`, true},
		{"between dates", `{"property":"x","operator":"between","value":{"from":"2026-01-01T00:00:00Z","to":"2026-02-01T00:00:00Z"}}`, true},
		{"notBetween dates", `{"property":"x","operator":"notBetween","value":{"from":"2026-01-01T00:00:00Z","to":"2026-02-01T00:00:00Z"}}`, true},
		{"equals a preset", `{"property":"x","operator":"=","value":{"preset":"lastMonth"}}`, true},
		{"not an object", `[]`, false},
		{"missing operator", `{"property":"x"}`, false},
		{"both property and relation", `{"property":"x","relation":"r","operator":"isEmpty"}`, false},
		{"neither property nor relation", `{"operator":"isEmpty"}`, false},
		{"empty operator with a value", `{"property":"x","operator":"isEmpty","value":1}`, false},
		{"comparison without a value", `{"property":"x","operator":"="}`, false},
		{"null value", `{"property":"x","operator":"=","value":null}`, false},
		{"unknown operator", `{"property":"x","operator":"like","value":"a"}`, false},
		{"containsAny with a string", `{"property":"x","operator":"containsAny","value":"a"}`, false},
		{"list with a number", `{"property":"x","operator":"in","value":[1]}`, false},
		{"not on a comparison", `{"property":"x","operator":"=","value":"a","not":true}`, false},
		{"not that is not a boolean", `{"property":"x","operator":"isEmpty","not":"yes"}`, false},
		{"unknown key", `{"property":"x","operator":"=","value":"a","extra":1}`, false},
		{"date range on a relation", `{"relation":"x","operator":"between","value":{"preset":"today"}}`, false},
		{"date range with a bad operator", `{"property":"x","operator":">","value":{"preset":"today"}}`, false},
		{"between with a scalar", `{"property":"x","operator":"between","value":"a"}`, false},
		{"unknown preset", `{"property":"x","operator":"=","value":{"preset":"last5Years"}}`, false},
		{"preset with an extra key", `{"property":"x","operator":"=","value":{"preset":"today","from":"x"}}`, false},
		{"range that is not a date-time", `{"property":"x","operator":"between","value":{"from":"yesterday","to":"2026-02-01T00:00:00Z"}}`, false},
		{"range without to", `{"property":"x","operator":"between","value":{"from":"2026-01-01T00:00:00Z"}}`, false},
		{"nested object value", `{"property":"x","operator":"=","value":[["a"]]}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := scorecardValidateCondition(tc.condition)
			if (err == nil) != tc.valid {
				t.Fatalf("%s: error %v, want valid = %t", tc.condition, err, tc.valid)
			}
		})
	}
}

func TestScorecardCustomFieldValidation(t *testing.T) {
	cases := []struct {
		name, value, reserved string
		relations, valid      bool
	}{
		{"empty object", "{}", "", false, true},
		{"properties of any type", `{"tier":"gold","n":3,"on":true,"list":["a"],"obj":{"a":1},"none":null}`, "", false, true},
		{"key with a backslash", `{"a\\b":1}`, "", false, true},
		{"key with a space", `{"a b":1}`, "", false, false},
		{"not an object", "[]", "", false, false},
		{"null", "null", "", false, false},
		{"relation values", `{"owner":"a","teams":["a","b"],"none":null,"$team":["t"]}`, "group", true, true},
		{"the group relation of a scorecard", `{"group":"g"}`, "group", true, false},
		{"the scorecard relation of a rule", `{"scorecard":"s"}`, "scorecard", true, false},
		{"group is a valid rule relation", `{"group":"g"}`, "scorecard", true, true},
		{"$team is not a property key", `{"$team":"t"}`, "", false, false},
		{"relation with a number", `{"owner":1}`, "group", true, false},
		{"relation list with a number", `{"owner":["a",1]}`, "group", true, false},
		{"relation with an object", `{"owner":{}}`, "group", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := scorecardValidateCustomFields(tc.value, tc.relations, tc.reserved)
			if (err == nil) != tc.valid {
				t.Fatalf("%s: error %v, want valid = %t", tc.value, err, tc.valid)
			}
		})
	}
}

func scorecardTestRule(id, level string) types.Object {
	return types.ObjectValueMust(scorecardRuleAttrTypes(), map[string]attr.Value{
		"identifier":  types.StringValue(id),
		"title":       types.StringValue("Title"),
		"description": types.StringNull(),
		"level":       types.StringValue(level),
		"query":       types.ObjectNull(scorecardQueryAttrTypes()),
		"properties":  jsontypes.NewNormalizedNull(),
		"relations":   jsontypes.NewNormalizedNull(),
	})
}

func scorecardTestLevels(titles ...string) types.List {
	values := make([]attr.Value, 0, len(titles))
	for _, title := range titles {
		values = append(values, types.ObjectValueMust(scorecardLevelAttrTypes(), map[string]attr.Value{"title": types.StringValue(title), "color": types.StringValue("blue")}))
	}
	return types.ListValueMust(types.ObjectType{AttrTypes: scorecardLevelAttrTypes()}, values)
}

func scorecardTestRules(rules ...types.Object) types.List {
	values := make([]attr.Value, 0, len(rules))
	for _, rule := range rules {
		values = append(values, rule)
	}
	return types.ListValueMust(types.ObjectType{AttrTypes: scorecardRuleAttrTypes()}, values)
}

func TestScorecardRulesAndLevelsValidation(t *testing.T) {
	ctx := context.Background()
	levelsType := types.ObjectType{AttrTypes: scorecardLevelAttrTypes()}
	cases := []struct {
		name    string
		levels  types.List
		rules   types.List
		wantErr string
	}{
		{"empty levels and no rules", scorecardTestLevels(), scorecardTestRules(), ""},
		{"every rule level is configured", scorecardTestLevels("Gold", "Silver"), scorecardTestRules(scorecardTestRule("a", "Gold"), scorecardTestRule("b", "Silver")), ""},
		{"a rule level that is not configured", scorecardTestLevels("Gold"), scorecardTestRules(scorecardTestRule("a", "Bronze")), "Unknown rule level"},
		{"empty levels with a rule", scorecardTestLevels(), scorecardTestRules(scorecardTestRule("a", "Gold")), "Unknown rule level"},
		{"levels not configured", types.ListNull(levelsType), scorecardTestRules(scorecardTestRule("a", "Anything")), ""},
		{"levels unknown", types.ListUnknown(levelsType), scorecardTestRules(scorecardTestRule("a", "Anything")), ""},
		{"duplicate level titles", scorecardTestLevels("Gold", "Gold"), scorecardTestRules(), "Duplicate level title"},
		{"duplicate rule identifiers", scorecardTestLevels("Gold"), scorecardTestRules(scorecardTestRule("a", "Gold"), scorecardTestRule("a", "Gold")), "Duplicate rule identifier"},
		{"unknown rules", scorecardTestLevels("Gold"), types.ListUnknown(types.ObjectType{AttrTypes: scorecardRuleAttrTypes()}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := scorecardValidateRulesAndLevels(ctx, scorecardModel{Levels: tc.levels, Rules: tc.rules})
			switch {
			case tc.wantErr == "" && diags.HasError():
				t.Fatalf("unexpected error: %v", diags)
			case tc.wantErr != "":
				found := false
				for _, d := range diags {
					found = found || d.Summary() == tc.wantErr
				}
				if !found {
					t.Fatalf("want %q, got %v", tc.wantErr, diags)
				}
			}
		})
	}
}

// The schema descriptions repeat the grammar text of the validators; they must not drift apart.
func TestScorecardDescriptionsStateValidatorRules(t *testing.T) {
	for name, pair := range map[string][2]string{
		"blueprint":       {scorecardBlueprintDescription, scorecardBlueprintRule},
		"identifier":      {scorecardIdentifierDescription, scorecardIdentifierRule},
		"conditions":      {scorecardConditionsDescription, scorecardConditionsRule},
		"properties":      {scorecardPropertiesDescription, scorecardPropertiesRule},
		"relations":       {scorecardRelationsDescription, scorecardRelationsRule},
		"rule properties": {scorecardRulePropertiesDescription, scorecardPropertiesRule},
		"rule relations":  {scorecardRuleRelationsDescription, scorecardRuleRelationsRule},
	} {
		if !strings.Contains(pair[0], pair[1]) {
			t.Errorf("the %s description does not contain the validator rule %q", name, pair[1])
		}
	}
}
