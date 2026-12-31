// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func runScorecardGroupStringValidators(validators []validator.String, value types.String) []string {
	var problems []string
	for _, v := range validators {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("identifier"), ConfigValue: value}, resp)
		for _, d := range resp.Diagnostics {
			problems = append(problems, d.Summary()+": "+d.Detail())
		}
	}
	return problems
}

func TestScorecardGroupIdentifierValidators(t *testing.T) {
	hundred := strings.Repeat("a", 100)
	group := scorecardGroupIdentifierValidators()
	accepted := []string{"production-readiness", "a/b", "a:b=c", "é_1", `a\b`, "a'b+c", hundred, "a.b", "a..b"}
	for _, id := range accepted {
		if problems := runScorecardGroupStringValidators(group, types.StringValue(id)); len(problems) != 0 {
			t.Errorf("group identifier %q must be accepted, got %v", id, problems)
		}
		if problem := scorecardGroupIdentifierProblem(id); problem != "" {
			t.Errorf("scorecardGroupIdentifierProblem(%q) = %q, want empty", id, problem)
		}
	}
	rejected := []string{"", ".", "..", "a b", "a,b", "a$b", hundred + "a"}
	for _, id := range rejected {
		if problems := runScorecardGroupStringValidators(group, types.StringValue(id)); len(problems) == 0 {
			t.Errorf("group identifier %q must be rejected", id)
		}
		if problem := scorecardGroupIdentifierProblem(id); problem == "" {
			t.Errorf("scorecardGroupIdentifierProblem(%q) must name a problem", id)
		}
	}

	rule := scorecardGroupRuleIdentifierValidators()
	for _, id := range []string{"has-owner", "a=b@c_d", `a\b`, "A9"} {
		if problems := runScorecardGroupStringValidators(rule, types.StringValue(id)); len(problems) != 0 {
			t.Errorf("rule identifier %q must be accepted, got %v", id, problems)
		}
	}
	for _, id := range []string{"a.b", "a/b", "é", "", "a b", strings.Repeat("a", 101)} {
		if problems := runScorecardGroupStringValidators(rule, types.StringValue(id)); len(problems) == 0 {
			t.Errorf("rule identifier %q must be rejected", id)
		}
	}

	for name, value := range map[string]types.String{"null": types.StringNull(), "unknown": types.StringUnknown()} {
		if problems := runScorecardGroupStringValidators(group, value); len(problems) != 0 {
			t.Errorf("%s group identifier must not produce a diagnostic, got %v", name, problems)
		}
		if problems := runScorecardGroupStringValidators(rule, value); len(problems) != 0 {
			t.Errorf("%s rule identifier must not produce a diagnostic, got %v", name, problems)
		}
	}
}

func scorecardGroupMapProblems(v scorecardGroupJSONMapValidator, value types.String) []string {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("group_properties"), ConfigValue: value}, resp)
	var out []string
	for _, d := range resp.Diagnostics {
		out = append(out, d.Summary()+": "+d.Detail())
	}
	return out
}

func testScorecardGroupDiagPaths(diags []*tfprotov6.Diagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError && d.Attribute != nil {
			out = append(out, d.Attribute.String())
		}
	}
	return out
}

func TestScorecardGroupMapValidators(t *testing.T) {
	properties := scorecardGroupJSONMapValidator{}
	relations := scorecardGroupJSONMapValidator{Relations: true}
	forbiddenGroup := scorecardGroupJSONMapValidator{Relations: true, Forbidden: "group"}
	forbiddenScorecard := scorecardGroupJSONMapValidator{Relations: true, Forbidden: "scorecard"}

	accept := []struct {
		name  string
		v     scorecardGroupJSONMapValidator
		value string
	}{
		{"property key owner", properties, `{"owner":"x"}`},
		{"property key with =", properties, `{"a=b":1}`},
		{"empty object", properties, `{}`},
		{"relation $team with an array", relations, `{"$team":["t1","t2"]}`},
		{"relation null", relations, `{"x":null}`},
		{"relation single identifier", relations, `{"x":"y"}`},
		{"group relations may use scorecard", forbiddenGroup, `{"scorecard":"x"}`},
		{"scorecard relations may use group", forbiddenScorecard, `{"group":"x"}`},
	}
	for _, tc := range accept {
		if problems := scorecardGroupMapProblems(tc.v, types.StringValue(tc.value)); len(problems) != 0 {
			t.Errorf("%s: %s must be accepted, got %v", tc.name, tc.value, problems)
		}
	}
	reject := []struct {
		name  string
		v     scorecardGroupJSONMapValidator
		value string
	}{
		{"property key with a dot", properties, `{"a.b":1}`},
		{"$team in a property map", properties, `{"$team":1}`},
		{"relation number value", relations, `{"x":1}`},
		{"relation list with a number", relations, `{"x":["a",2]}`},
		{"array instead of object", properties, `[1]`},
		{"string instead of object", relations, `"x"`},
		{"group key in scorecard_relations", forbiddenGroup, `{"group":"x"}`},
		{"scorecard key in rule relations", forbiddenScorecard, `{"scorecard":"x"}`},
	}
	for _, tc := range reject {
		if problems := scorecardGroupMapProblems(tc.v, types.StringValue(tc.value)); len(problems) == 0 {
			t.Errorf("%s: %s must be rejected", tc.name, tc.value)
		}
	}
	for _, value := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue("not json")} {
		if problems := scorecardGroupMapProblems(relations, value); len(problems) != 0 {
			t.Errorf("%v must not produce a diagnostic here, got %v", value, problems)
		}
	}

	// Cross-checks run in ValidateConfig and report at the offending path.
	h := newTestScorecardGroupHarness(t, newTestScorecardGroupServer(t))
	filter := map[string]any{"combinator": "and", "conditions": []any{testScorecardGroupTierCondition}}
	base := func() map[string]any { return testScorecardGroupShared("grp") }
	cases := []struct {
		name   string
		mutate func(c map[string]any)
		path   string
		// detail is text the diagnostic must contain: a rule is a set element, so its identifier is named in the detail.
		detail string
	}{
		{"filters key not in blueprints", func(c map[string]any) { c["filters"] = map[string]any{"other": filter} }, `AttributeName("filters").ElementKeyString("other")`, ""},
		{"duplicate rule identifiers", func(c map[string]any) {
			c["rules"] = []any{testScorecardGroupRule("dup", "Basic", testScorecardGroupOwnerCondition), testScorecardGroupRule("dup", "Gold", testScorecardGroupOwnerCondition)}
		}, `AttributeName("rules")`, `"dup"`},
		{"duplicate level titles", func(c map[string]any) {
			c["levels"] = []any{map[string]any{"title": "Basic", "color": "blue"}, map[string]any{"title": "Basic", "color": "gold"}}
		}, `AttributeName("levels").ElementKeyInt(1).AttributeName("title")`, ""},
		{"rule level not in levels", func(c map[string]any) {
			c["rules"] = []any{testScorecardGroupRule("r", "Platinum", testScorecardGroupOwnerCondition)}
		}, `AttributeName("rules")`, `"r"`},
		{"duplicate rule identifiers in a member", func(c map[string]any) {
			delete(c, "blueprints")
			delete(c, "rules")
			c["scorecards"] = map[string]any{"service": map[string]any{"rules": []any{
				testScorecardGroupRule("dup", "Basic", testScorecardGroupOwnerCondition), testScorecardGroupRule("dup", "Gold", testScorecardGroupOwnerCondition),
			}}}
		}, `AttributeName("scorecards").ElementKeyString("service").AttributeName("rules")`, `"dup"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(cfg)
			diags := h.Validate(h.Config(cfg))
			paths := testScorecardGroupDiagPaths(diags)
			found := false
			for _, d := range diags {
				if d.Attribute != nil && d.Attribute.String() == tc.path && strings.Contains(d.Detail, tc.detail) {
					found = true
				}
			}
			if !found {
				t.Errorf("want an error at %s, got paths %v (%s)", tc.path, paths, testScorecardGroupDiagText(diags))
			}
		})
	}

	// Unknown inputs produce no cross-check diagnostic.
	unknown := base()
	unknown["rules"] = testScorecardGroupUnknown{}
	unknown["filters"] = testScorecardGroupUnknown{}
	unknown["levels"] = testScorecardGroupUnknown{}
	if diags := h.Validate(h.Config(unknown)); testScorecardGroupHasError(diags) {
		t.Errorf("unknown rules, filters and levels must not fail validation: %s", testScorecardGroupDiagText(diags))
	}
}
