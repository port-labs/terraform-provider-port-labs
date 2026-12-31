// SPDX-License-Identifier: MPL-2.0

package scorecards

import (
	"fmt"
	portacctest "github.com/port-experimental/port_labs_tf_provider/internal/acctest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

const scorecardAccValidationBlueprint = "tf-acc-scorecard-validation"

// scorecardAccValidationConfig renders a configuration that is valid except for the parts the case replaces.
func scorecardAccValidationConfig(blueprint, identifier, body string) string {
	return scorecardAccConfig(blueprint, identifier, "Validation", body)
}

func TestAccPortScorecard_validation(t *testing.T) {
	const (
		badCondition = "Invalid condition"
		badCustom    = "Invalid custom fields"
	)
	rule := func(spec scorecardAccRuleSpec) string { return scorecardAccRules(spec) }
	withCondition := func(condition string) string {
		return rule(scorecardAccRuleSpec{ID: "check", Title: "Check", Conditions: []string{condition}})
	}
	withRuleExtra := func(extra string) string {
		return rule(scorecardAccRuleSpec{ID: "check", Title: "Check", Extra: extra})
	}
	valid := scorecardAccDefaultRules()
	identifier := "tf-acc-scorecard-validation"
	cases := []struct {
		name       string
		blueprint  string
		identifier string
		body       string
		expect     string
	}{
		{"blueprint grammar", "bad blueprint", identifier, valid, "Invalid blueprint identifier"},
		{"identifier with two dots", scorecardAccValidationBlueprint, "..", valid, "Invalid scorecard identifier"},
		{"identifier with a comma", scorecardAccValidationBlueprint, "a,b", valid, "Invalid scorecard identifier"},
		{"identifier with a space", scorecardAccValidationBlueprint, "a b", valid, "Invalid scorecard identifier"},
		{"rule identifier with a space", scorecardAccValidationBlueprint, identifier, rule(scorecardAccRuleSpec{ID: "a b", Title: "Check"}), "Invalid rule identifier"},
		{"duplicate rule identifiers", scorecardAccValidationBlueprint, identifier,
			scorecardAccRules(scorecardAccRuleSpec{ID: "same", Title: "One"}, scorecardAccRuleSpec{ID: "same", Title: "Two"}), "Duplicate rule identifier"},
		{"combinator", scorecardAccValidationBlueprint, identifier, rule(scorecardAccRuleSpec{ID: "check", Title: "Check", Combinator: "xor"}), "Invalid Attribute Value Match"},
		{"empty conditions", scorecardAccValidationBlueprint, identifier, "  rules = [{\n    identifier = \"check\"\n    title = \"Check\"\n    level = \"Gold\"\n    query = { combinator = \"and\", conditions = [] }\n  }]", "Invalid Attribute Value"},
		{"condition is not JSON", scorecardAccValidationBlueprint, identifier, withCondition(`"{not json"`), badCondition},
		{"condition is not an object", scorecardAccValidationBlueprint, identifier, withCondition(`jsonencode(["a"])`), badCondition},
		{"condition without operator", scorecardAccValidationBlueprint, identifier, withCondition(`jsonencode({ property = "a" })`), badCondition},
		{"condition with property and relation", scorecardAccValidationBlueprint, identifier,
			withCondition(`jsonencode({ property = "a", relation = "b", operator = "isEmpty" })`), badCondition},
		{"condition with unknown key", scorecardAccValidationBlueprint, identifier,
			withCondition(`jsonencode({ property = "a", operator = "=", value = "x", extra = true })`), badCondition},
		{"comparison without value", scorecardAccValidationBlueprint, identifier, withCondition(`jsonencode({ property = "a", operator = "=" })`), badCondition},
		{"isEmpty with value", scorecardAccValidationBlueprint, identifier, withCondition(`jsonencode({ property = "a", operator = "isEmpty", value = "x" })`), badCondition},
		{"containsAny without list", scorecardAccValidationBlueprint, identifier, withCondition(`jsonencode({ property = "a", operator = "containsAny", value = "x" })`), badCondition},
		{"between without date range", scorecardAccValidationBlueprint, identifier, withCondition(`jsonencode({ property = "a", operator = "between", value = "x" })`), badCondition},
		{"date range with a bad date", scorecardAccValidationBlueprint, identifier,
			withCondition(`jsonencode({ property = "a", operator = "between", value = { from = "yesterday", to = "today" } })`), badCondition},
		{"unknown preset", scorecardAccValidationBlueprint, identifier,
			withCondition(`jsonencode({ property = "a", operator = "=", value = { preset = "lastCentury" } })`), badCondition},
		{"level color", scorecardAccValidationBlueprint, identifier,
			`  levels = [{ title = "Only", color = "magenta" }]` + "\n" + rule(scorecardAccRuleSpec{ID: "check", Title: "Check", Level: "Only"}), "Invalid Attribute Value Match"},
		{"duplicate level titles", scorecardAccValidationBlueprint, identifier,
			`  levels = [{ title = "Same", color = "red" }, { title = "Same", color = "blue" }]` + "\n" + rule(scorecardAccRuleSpec{ID: "check", Title: "Check", Level: "Same"}), "Duplicate level title"},
		{"rule level not in levels", scorecardAccValidationBlueprint, identifier,
			`  levels = [{ title = "Only", color = "red" }]` + "\n" + rule(scorecardAccRuleSpec{ID: "check", Title: "Check", Level: "Missing"}), "Unknown rule level"},
		{"properties not an object", scorecardAccValidationBlueprint, identifier, `  properties = jsonencode(["a"])` + "\n" + valid, badCustom},
		{"property key with a space", scorecardAccValidationBlueprint, identifier, `  properties = jsonencode({ "a b" = "x" })` + "\n" + valid, badCustom},
		{"relation key group", scorecardAccValidationBlueprint, identifier, `  relations = jsonencode({ group = "x" })` + "\n" + valid, badCustom},
		{"rule relation key scorecard", scorecardAccValidationBlueprint, identifier, withRuleExtra(`      relations = jsonencode({ scorecard = "x" })`), badCustom},
		{"relation value not a string", scorecardAccValidationBlueprint, identifier, `  relations = jsonencode({ owner = 1 })` + "\n" + valid, badCustom},
		{"rule properties not an object", scorecardAccValidationBlueprint, identifier, withRuleExtra(`      properties = jsonencode("x")`), badCustom},
	}
	steps := make([]resource.TestStep, 0, len(cases)+1)
	for _, c := range cases {
		steps = append(steps, resource.TestStep{
			Config:      scorecardAccValidationConfig(c.blueprint, c.identifier, c.body),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(regexp.QuoteMeta(c.expect)),
		})
	}
	// A backslash in a rule identifier and the $team relation key are valid: the configuration plans a create.
	validBody := fmt.Sprintf("  relations = jsonencode({ \"$team\" = [\"platform\"] })\n%s", rule(scorecardAccRuleSpec{
		ID: `a\\b`, Title: "Backslash", Extra: `      relations = jsonencode({ "$team" = ["platform"] })`,
	}))
	steps = append(steps, resource.TestStep{
		Config:             scorecardAccValidationConfig(scorecardAccValidationBlueprint, identifier, validBody),
		PlanOnly:           true,
		ExpectNonEmptyPlan: true,
		ConfigPlanChecks: resource.ConfigPlanChecks{
			PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(scorecardAccResource, plancheck.ResourceActionCreate)},
		},
	})
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { scorecardAccPreCheck(t) },
		ProtoV6ProviderFactories: portacctest.ProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.RequireAbove(tfversion.Version1_12_0)},
		Steps:                    steps,
	})
}
